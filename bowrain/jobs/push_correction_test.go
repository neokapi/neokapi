package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/changes"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	bowsync "github.com/neokapi/neokapi/bowrain/sync"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
)

// A checkout is one copy of a project's files, pushed as a released kapi
// pushes them: it reads the tree the server serves, resolves each block
// against it, and sends the blocks whose record the tree does not list.
type checkout struct {
	t      *testing.T
	deps   *WorkerDeps
	pid    string
	stream string
	// force sends every block, as `kapi push --force` does.
	force bool
	// decorate changes the blocks a push reads, for a reader of another
	// version.
	decorate func(*model.Block)
	pushes   int
	// files is what the translated files of guide.md hold: for each
	// language, the wording of each paragraph, empty for none.
	files map[string][]string
	// stated is the status the translated files give each translation.
	stated model.Status
	// sent is how many blocks the last push sent, and sentTranslations how many
	// translations of the translated files.
	sent             int
	sentTranslations int
	// parts is what the last push reported.
	parts venue.PushParts
}

const guide = "guide.md"

func newCheckout(t *testing.T, pid string) *checkout {
	t.Helper()
	deps := newTestWorkerDeps(t)
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(), &store.Project{
		ID: pid, Name: pid, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
	}))
	return &checkout{t: t, deps: deps, pid: pid, stream: "main"}
}

// read is the file as a Markdown reader reads it: a paragraph for each text,
// named by its place.
func (c *checkout) read(texts []string) []*model.Block {
	out := make([]*model.Block, len(texts))
	for i, text := range texts {
		b := &model.Block{ID: fmt.Sprintf("tu%d", i+1), Name: fmt.Sprintf("p#%d", i+1), Type: "paragraph", Translatable: true}
		b.SetSourceText(text)
		if c.decorate != nil {
			c.decorate(b)
		}
		out[i] = b
	}
	return out
}

func (c *checkout) tree() venue.Tree {
	c.t.Helper()
	tree, err := bowsync.NewDiffEngine(c.deps.ContentStore, nil).LoadTree(c.t.Context(), c.pid, c.stream, nil)
	require.NoError(c.t, err)
	return tree
}

// push pushes guide.md with one paragraph for each text and returns what the
// push reported about sources changed on the server, never nil.
func (c *checkout) push(texts ...string) venue.PushMerges {
	c.t.Helper()
	return c.pushBlocks(c.read(texts), nil)
}

// pushNothing pushes the checkout after guide.md was deleted. Another file
// stays, since a push that declares no file at all is no removal.
func (c *checkout) pushNothing() {
	c.t.Helper()
	other := &model.Block{ID: "tu1", Name: "p#1", Type: "paragraph", Translatable: true}
	other.SetSourceText("Something else")
	c.pushFiles(map[string][]*model.Block{"other.md": {other}}, nil)
}

func (c *checkout) pushBlocks(blocks []*model.Block, extra map[string]any) venue.PushMerges {
	c.t.Helper()
	return c.pushFiles(map[string][]*model.Block{guide: blocks}, extra)
}

func (c *checkout) pushFiles(files map[string][]*model.Block, extra map[string]any) venue.PushMerges {
	c.t.Helper()
	ctx := c.t.Context()
	served := c.tree()
	host.ResolveIdentity(files, host.Priors{Documents: served.Units(), Units: served.Priors()})
	held := served.Holds()
	var send []*pb.SyncBlock
	items := []map[string]string{}
	for name, blocks := range files {
		items = append(items, map[string]string{"name": name, "format": "markdown"})
		for _, b := range blocks {
			if !held(convergence.BlockKey(b), venue.RecordHash(b, "en")) || c.force {
				send = append(send, venue.BlockToProto(b, name))
			}
		}
	}
	more := c.fileTranslations(served, files[guide])
	c.pushes++
	c.sent = len(send)
	manifest := map[string]any{
		"stream": c.stream, "tree": venue.TreeFromBlocks(files), "scope": []string{"*.md"}, "items": items,
	}
	maps.Copy(manifest, extra)
	job := uploadPush(c.t, c.deps, fmt.Sprintf("%s-%s-%d", c.pid, id.New(), c.pushes), c.pid, send, manifest, more...)
	require.NoError(c.t, ProcessSyncPushJobForTest(ctx, c.deps, job.ID))
	c.readParts(job.PushID)
	if c.parts.Merges == nil {
		return venue.PushMerges{}
	}
	return *c.parts.Merges
}

// readParts reads what the push reported.
func (c *checkout) readParts(pushID string) {
	c.t.Helper()
	raw, err := c.deps.JobStore.PushParts(c.t.Context(), pushID)
	require.NoError(c.t, err)
	c.parts = venue.PushParts{}
	if raw != "" {
		require.NoError(c.t, json.Unmarshal([]byte(raw), &c.parts))
	}
}

// fileTranslations are the chunks of what the translated files hold for
// blocks and the server says it lacks, as a push sends them.
func (c *checkout) fileTranslations(served venue.Tree, blocks []*model.Block) []*pb.SyncChunk {
	c.t.Helper()
	c.sentTranslations = 0
	if len(c.files) == 0 {
		return nil
	}
	languages := slices.Sorted(maps.Keys(c.files))
	said, err := bowsync.NewDiffEngine(c.deps.ContentStore, nil).MarkLacking(c.t.Context(), c.pid, c.stream, served, languages)
	require.NoError(c.t, err)
	require.True(c.t, said)
	lacking := served.Lacking()
	var chunks []*pb.SyncChunk
	for _, language := range languages {
		chunk := &pb.SyncChunk{ContentType: venue.TranslationsChunk}
		for i, text := range c.files[language] {
			if text == "" || i >= len(blocks) || !lacking(guide, convergence.BlockKey(blocks[i]), language) {
				continue
			}
			st, err := venue.TranslationToProto(venue.FileTranslation{
				Item: guide, Unit: convergence.BlockKey(blocks[i]), Key: model.Variant(model.LocaleID(language)),
				Edition: model.Edition{
					Runs:    []model.Run{{Text: &model.TextRun{Text: text}}},
					Status:  c.stated,
					Derived: &model.Derivation{Rev: venue.SourceRevision(blocks[i], "en")},
				},
			})
			require.NoError(c.t, err)
			chunk.Translations = append(chunk.Translations, st)
		}
		chunk.RecordCount = int32(len(chunk.Translations))
		c.sentTranslations += len(chunk.Translations)
		if len(chunk.Translations) > 0 {
			chunks = append(chunks, chunk)
		}
	}
	return chunks
}

func (c *checkout) rows() []*venue.StoredBlock {
	c.t.Helper()
	rows, err := c.deps.ContentStore.GetBlocks(c.t.Context(), store.BlockQuery{ProjectID: c.pid, Stream: c.stream, ItemName: guide, Order: store.BlockOrderDocument})
	require.NoError(c.t, err)
	return rows
}

// texts are the paragraphs the server holds, in document order.
func (c *checkout) texts() []string {
	c.t.Helper()
	var out []string
	for _, r := range c.rows() {
		out = append(out, r.Block.SourceText())
	}
	return out
}

// correct changes the paragraph that reads from to read to, as a person does
// in the web editor: through the block write, under one correlation id, with
// the change service's record on the audit trail.
func (c *checkout) correct(from, to string) {
	c.t.Helper()
	ctx, correlation := changes.WithChange(c.t.Context(), "")
	c.write(ctx, from, to)
	c.audit(ctx, correlation)
}

// audit records a change as the change service does, on the audit trail.
func (c *checkout) audit(ctx context.Context, correlation string) {
	c.t.Helper()
	pg := c.deps.ContentStore.(*bstore.PostgresStore)
	_, err := pg.DB().ExecContext(ctx,
		`INSERT INTO audit_log (event_id, project_id, event_type, actor, data)
		 VALUES ($1, $2, 'content.changed', 'maria', jsonb_build_object('correlation_id', $3::text))`,
		id.New(), c.pid, correlation)
	require.NoError(c.t, err)
}

func (c *checkout) write(ctx context.Context, from, to string) {
	c.t.Helper()
	for _, r := range c.rows() {
		if r.Block.SourceText() != from {
			continue
		}
		_, err := c.deps.ContentStore.UpdateBlock(ctx, c.pid, c.stream, r.ID, func(cur *venue.StoredBlock) error {
			cur.Block.SetSourceText(to)
			return nil
		})
		require.NoError(c.t, err)
		return
	}
	require.Failf(c.t, "no such paragraph", "%q is not one of %v", from, c.texts())
}

// conflicts are the project's conflicts with a status, by the text pushed.
func (c *checkout) conflicts(status string) []string {
	c.t.Helper()
	pg := c.deps.ContentStore.(*bstore.PostgresStore)
	rows, err := pg.DB().QueryContext(c.t.Context(),
		`SELECT field, pushed_source FROM block_conflicts WHERE project_id=$1 AND stream=$2 AND status=$3 ORDER BY created_at, id`,
		c.pid, c.stream, status)
	require.NoError(c.t, err)
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var field, raw string
		require.NoError(c.t, rows.Scan(&field, &raw))
		var runs []model.Run
		require.NoError(c.t, json.Unmarshal([]byte(raw), &runs))
		if field == store.ConflictSource {
			out = append(out, model.RunsText(runs))
		} else {
			out = append(out, field)
		}
	}
	require.NoError(c.t, rows.Err())
	return out
}

// forgetBases drops what the server recorded about the files, so its blocks
// stand as they were stored before it recorded anything.
func (c *checkout) forgetBases() {
	c.t.Helper()
	pg := c.deps.ContentStore.(*bstore.PostgresStore)
	_, err := pg.DB().ExecContext(c.t.Context(), `DELETE FROM pushed_blocks WHERE project_id=$1`, c.pid)
	require.NoError(c.t, err)
}

// A file nobody edited is behind a correction made on the server. A push that
// carries it changes nothing of the correction, whether the push sends the
// block or leaves it out because the tree lists it, and it asks nobody.
func TestAPushKeepsACorrectionItsFileIsBehind(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%v", force), func(t *testing.T) {
			c := newCheckout(t, fmt.Sprintf("behind-%v", force))
			c.push("Hello", "Read on")
			c.correct("Hello", "Hello there")
			key := c.rows()[0].SourceID

			c.force = force
			got := c.push("Hello", "Read on, please")
			assert.Equal(t, []string{"Hello there", "Read on, please"}, c.texts())
			assert.Equal(t, 1, got.Kept)
			assert.Equal(t, []venue.MergedUnit{{Item: guide, Unit: key}}, got.KeptUnits)
			assert.Zero(t, got.Conflicts)

			// And again, for a push that finds the same state.
			c.push("Hello", "Read on, please, once more")
			assert.Equal(t, []string{"Hello there", "Read on, please, once more"}, c.texts())
			assert.Empty(t, c.conflicts("open"))
			assert.Equal(t, key, c.rows()[0].SourceID, "the paragraph is still the same block")
		})
	}
}

// Two people changed one paragraph to two texts. The server keeps its own,
// records the file's, and a push that repeats it adds nothing. A later edit of
// the file replaces the pushed text in the one conflict.
func TestAPushThatClashesLeavesOneConflict(t *testing.T) {
	c := newCheckout(t, "clash")
	c.push("Hello", "Read on")
	c.correct("Hello", "Hello there")

	got := c.push("Hello, world", "Read on, please")
	assert.Equal(t, []string{"Hello there", "Read on, please"}, c.texts(), "the rest of the push lands")
	require.Equal(t, 1, got.Conflicts)
	require.Len(t, got.ConflictUnits, 1)
	first := got.ConflictUnits[0]
	assert.Equal(t, store.ConflictSource, first.Field)
	assert.NotEmpty(t, first.ID)
	assert.Equal(t, []string{"Hello, world"}, c.conflicts("open"))

	again := c.push("Hello, world", "Read on, please")
	require.Len(t, again.ConflictUnits, 1)
	assert.Equal(t, first.ID, again.ConflictUnits[0].ID)
	assert.Equal(t, []string{"Hello, world"}, c.conflicts("open"))

	later := c.push("Hello, everyone", "Read on, please")
	require.Len(t, later.ConflictUnits, 1)
	assert.Equal(t, first.ID, later.ConflictUnits[0].ID)
	assert.Equal(t, []string{"Hello, everyone"}, c.conflicts("open"))
	assert.Equal(t, "Hello there", c.texts()[0])
}

// An open conflict ends by itself when the file goes back to the text it last
// pushed, and when it takes the server's.
func TestAConflictEndsWhenTheTwoSidesAgree(t *testing.T) {
	for name, back := range map[string]string{"the file takes back its edit": "Hello", "the file takes the server's text": "Hello there"} {
		t.Run(name, func(t *testing.T) {
			c := newCheckout(t, "ends-"+back)
			c.push("Hello", "Read on")
			c.correct("Hello", "Hello there")
			c.push("Hello, world", "Read on")
			require.Len(t, c.conflicts("open"), 1)

			got := c.push(back, "Read on")
			assert.Empty(t, c.conflicts("open"))
			assert.Equal(t, []string{"Hello, world"}, c.conflicts("ended"))
			assert.Equal(t, "Hello there", c.texts()[0])
			assert.Zero(t, got.Conflicts)
		})
	}
}

// Once the file holds the correction, the next edit of the file is an edit of
// that text, and lands.
func TestAnEditOfACorrectedFileLands(t *testing.T) {
	c := newCheckout(t, "edit-after")
	c.push("Hello", "Read on")
	c.correct("Hello", "Hello there")
	c.push("Hello there", "Read on, please")
	got := c.push("Hello there, world", "Read on, please")
	assert.Equal(t, []string{"Hello there, world", "Read on, please"}, c.texts())
	assert.True(t, got.Empty())
}

// A block stored before the server recorded what files hold has no base. The
// history says whether somebody changed it since its last push: a correction
// stays and a person is asked, and a block only pushes wrote takes the file's
// text, as every push before this one did.
func TestABlockWithNoBaseIsReadFromTheHistory(t *testing.T) {
	c := newCheckout(t, "no-base")
	c.push("Hello", "Read on", "The end")
	c.correct("Hello", "Hello there")
	c.forgetBases()

	got := c.push("Hello", "Read on, please", "The end")
	assert.Equal(t, []string{"Hello there", "Read on, please", "The end"}, c.texts())
	assert.Equal(t, 1, got.Conflicts, "the server cannot tell whether the file changed too, so it asks")
	assert.Equal(t, []string{"Hello"}, c.conflicts("open"))

	// The blocks the file and the server agree on have a base now.
	c.correct("The end", "The very end")
	got = c.push("Hello", "Read on, please", "The end")
	assert.Equal(t, "The very end", c.texts()[2])
	assert.Equal(t, 1, got.Kept)
	assert.Equal(t, 1, got.Conflicts)
}

// A rollback and a restore write translations and never the source, so the last
// change of the source decides, whatever happened to a translation after it: a
// person's edit stays, and a push's text gives way to the next one.
func TestARollbackAfterTheLastSourceChangeSaysNothingOfTheSource(t *testing.T) {
	rollback := func(c *checkout) {
		ctx, correlation := changes.WithChange(t.Context(), "")
		ctx = bstore.WithChangeContext(ctx, bstore.ChangeContext{Actor: "maria", CorrelationID: correlation, Reason: "rollback:1"})
		_, err := c.deps.ContentStore.UpdateBlock(ctx, c.pid, c.stream, c.rows()[0].ID, func(cur *venue.StoredBlock) error {
			cur.Block.SetTargetText("nb", "Hei")
			return nil
		})
		require.NoError(t, err)
		c.audit(ctx, correlation)
		c.forgetBases()
	}
	t.Run("after an edit", func(t *testing.T) {
		c := newCheckout(t, "rollback-edit")
		c.push("Hello", "Read on")
		c.correct("Hello", "Hello there")
		rollback(c)
		got := c.push("Hello", "Read on, please")
		assert.Equal(t, []string{"Hello there", "Read on, please"}, c.texts())
		assert.Equal(t, 1, got.Conflicts)
	})
	t.Run("after a push", func(t *testing.T) {
		c := newCheckout(t, "rollback-push")
		c.push("Hello", "Read on")
		rollback(c)
		got := c.push("Hello, world", "Read on")
		assert.Equal(t, []string{"Hello, world", "Read on"}, c.texts())
		assert.True(t, got.Empty())
	})
}

// Two branches that push to one stream in turn each replace the other's text,
// as they always did: neither is a change on the server. A correction outlives
// both, and a person is asked once about each text the branches hold.
func TestTwoBranchesThatPushToOneStream(t *testing.T) {
	c := newCheckout(t, "branches")
	c.push("Release text", "Read on")
	got := c.push("Main text", "Read on")
	assert.True(t, got.Empty())
	got = c.push("Release text", "Read on")
	assert.True(t, got.Empty())
	assert.Equal(t, "Release text", c.texts()[0], "the last push wins")

	c.correct("Release text", "Corrected text")
	got = c.push("Main text", "Read on")
	assert.Equal(t, 1, got.Conflicts)
	c.answer(store.AnswerServer, "")

	got = c.push("Release text", "Read on")
	assert.Equal(t, 1, got.Conflicts, "the other branch holds a text nobody was asked about")
	c.answer(store.AnswerServer, "")

	for _, text := range []string{"Main text", "Release text", "Main text"} {
		got = c.push(text, "Read on")
		assert.Zero(t, got.Conflicts, text)
		assert.Equal(t, "Corrected text", c.texts()[0], text)
	}
	assert.Empty(t, c.conflicts("open"))
}

// A file that is gone takes its corrected paragraph along, with what the server
// knows of the file. The correction is there again when the file is, and so is
// the question somebody left open.
func TestARetiredFileReturnsWithItsCorrection(t *testing.T) {
	t.Run("the file was behind", func(t *testing.T) {
		c := newCheckout(t, "retired-behind")
		c.push("Hello", "Read on")
		c.correct("Hello", "Hello there")
		c.pushNothing()
		require.Empty(t, c.rows())

		got := c.push("Hello", "Read on")
		assert.Equal(t, []string{"Hello there", "Read on"}, c.texts())
		assert.Equal(t, 1, got.Kept)
		assert.Zero(t, got.Conflicts)
	})
	t.Run("a conflict was open", func(t *testing.T) {
		c := newCheckout(t, "retired-open")
		c.push("Hello", "Read on")
		c.correct("Hello", "Hello there")
		c.push("Hello, world", "Read on")
		require.Len(t, c.conflicts("open"), 1)
		c.pushNothing()
		assert.Empty(t, c.conflicts("open"), "nobody is asked about a file that is gone")

		got := c.push("Hello, world", "Read on")
		assert.Equal(t, "Hello there", c.texts()[0])
		assert.Equal(t, 1, got.Conflicts)
		assert.Equal(t, []string{"Hello, world"}, c.conflicts("open"))
	})
}

// A correction that a push replaced before is the file's again: the last
// source change of the block is that push's, so the next push lands.
func TestAPushAfterACorrectionIsTheLastWord(t *testing.T) {
	c := newCheckout(t, "no-base-pushed")
	c.push("Hello")
	c.correct("Hello", "Hello there")
	c.push("Hello there")
	c.push("Hello there, world")
	c.forgetBases()
	got := c.push("Good morning")
	assert.Equal(t, []string{"Good morning"}, c.texts())
	assert.True(t, got.Empty())
}

// A reader of another version can give every block another digest although
// nobody edited a file. The blocks nobody corrected take the new reading, and
// a corrected one asks a person and loses nothing.
func TestAnotherReaderNeverLosesACorrection(t *testing.T) {
	c := newCheckout(t, "reader")
	c.push("Hello", "Read on")
	c.correct("Hello", "Hello there")
	c.decorate = func(b *model.Block) {
		b.SetSourceRuns([]model.Run{
			{Ph: &model.PlaceholderRun{ID: "1", Type: "code:mark", Data: "*"}},
			{Text: &model.TextRun{Text: b.SourceText()}},
		})
	}
	got := c.push("Hello", "Read on")
	assert.Equal(t, 1, got.Conflicts)
	rows := c.rows()
	require.Len(t, rows, 2)
	assert.Equal(t, "Hello there", rows[0].Block.SourceText())
	assert.Len(t, rows[1].Block.SourceRuns(), 2, "an uncorrected block takes the new reading")
}

// A paragraph removed from the file and corrected on the server stays, and a
// person is asked once. One nobody corrected goes, as before.
func TestARemovedBlockSomebodyCorrectedStays(t *testing.T) {
	c := newCheckout(t, "removed")
	c.push("Hello", "Read on", "The end")
	c.correct("Hello", "Hello there")

	got := c.push("The end")
	assert.ElementsMatch(t, []string{"Hello there", "The end"}, c.texts())
	require.Equal(t, 1, got.Conflicts)
	assert.Equal(t, store.ConflictRemoved, got.ConflictUnits[0].Field)
	assert.Equal(t, []string{store.ConflictRemoved}, c.conflicts("open"))
	assert.NotContains(t, c.tree()[guide].Keys, got.ConflictUnits[0].Unit,
		"no file is expected to hold it, so a client is not told to send the project again")

	again := c.push("The end, really")
	require.Equal(t, 1, again.Conflicts)
	assert.Equal(t, got.ConflictUnits[0].ID, again.ConflictUnits[0].ID)
	assert.ElementsMatch(t, []string{"Hello there", "The end, really"}, c.texts())
}

// The report names blocks by the key every client files them under.
func TestTheReportNamesTheBlocksKey(t *testing.T) {
	c := newCheckout(t, "names")
	c.push("Hello")
	c.correct("Hello", "Hello there")
	got := c.push("Hello, world")
	require.Len(t, got.ConflictUnits, 1)
	assert.Equal(t, convergence.BlockKey(&model.Block{Key: c.rows()[0].SourceID}), got.ConflictUnits[0].Unit)
	assert.Equal(t, guide, got.ConflictUnits[0].Item)
}

// answer settles the one open conflict as the decide route does: a text that
// is not the server's is written in the write that settles it.
func (c *checkout) answer(answer, text string) {
	c.t.Helper()
	ctx := c.t.Context()
	conflicts := c.deps.ContentStore.(store.ConflictStore)
	open, err := conflicts.ListOpenConflicts(ctx, c.pid, c.stream, store.SourceEditor{}, nil, 10)
	require.NoError(c.t, err)
	require.Len(c.t, open, 1)
	settled := store.ConflictAnswer{
		ID: open[0].ID, Answer: answer, By: store.SourceEditor{UserID: "maria"},
		ServerRevision: open[0].ServerRevision, PushedRevision: open[0].PushedRevision,
	}
	if answer == store.AnswerServer {
		require.NoError(c.t, conflicts.AnswerConflict(ctx, c.pid, settled))
		return
	}
	w, err := c.deps.ContentStore.(store.BlockWriteStore).BeginBlockWrite(store.WithConflictAnswer(ctx, settled), c.pid, c.stream)
	require.NoError(c.t, err)
	defer func() { _ = w.Rollback() }()
	held, err := w.Hold(ctx, open[0].ItemName, []string{open[0].Unit})
	require.NoError(c.t, err)
	require.Len(c.t, held, 1)
	held[0].Block.SetSourceText(text)
	require.NoError(c.t, w.Store(ctx, held))
	require.NoError(c.t, w.Commit())
}

// Once a person answered, a push that repeats the file's text changes nothing
// and asks nobody. An edit made in the file after the answer is a new
// question.
func TestAnAnsweredConflictIsNotAskedAgain(t *testing.T) {
	for answer, text := range map[string]string{
		store.AnswerServer: "Hello there", store.AnswerPushed: "Hello, world", store.AnswerText: "Welcome",
	} {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/force=%v", answer, force), func(t *testing.T) {
				c := newCheckout(t, fmt.Sprintf("answered-%s-%v", answer, force))
				c.push("Hello", "Read on")
				c.correct("Hello", "Hello there")
				c.push("Hello, world", "Read on")
				c.answer(answer, text)

				c.force = force
				got := c.push("Hello, world", "Read on, please")
				assert.Equal(t, []string{text, "Read on, please"}, c.texts())
				assert.Zero(t, got.Conflicts)
				assert.Empty(t, c.conflicts("open"))

				got = c.push("Hello, everyone", "Read on, please")
				if answer == store.AnswerPushed {
					assert.Equal(t, "Hello, everyone", c.texts()[0], "the two sides agreed, so the file's edit lands")
					return
				}
				assert.Equal(t, 1, got.Conflicts)
				assert.Equal(t, text, c.texts()[0])
			})
		}
	}
}
