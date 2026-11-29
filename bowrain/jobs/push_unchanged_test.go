package jobs

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// A push may carry blocks the venue already holds exactly as they arrive: a
// re-push, a retry after a crash, or a client that sends every block. The apply
// writes none of them. These tests push through the worker on PostgreSQL and
// count what each push wrote. A row an UPDATE touched has a new xmin even when
// every value is the same, so the tests count block and translation rows by
// xmin, and count block history rows, change log rows and push.completed
// events.

const unchangedItem = "docs/guide.md"

// unchangedFixture is one project on a worker with an event bus that records.
type unchangedFixture struct {
	deps    *WorkerDeps
	bus     *recordingBus
	project string
	jobs    int
}

func newUnchangedFixture(t *testing.T) *unchangedFixture {
	t.Helper()
	deps := newTestWorkerDeps(t)
	bus := &recordingBus{}
	deps.EventBus = bus
	project := "p-unchanged"
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(), &store.Project{
		ID: project, Name: "Unchanged", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "ws-1",
	}))
	return &unchangedFixture{deps: deps, bus: bus, project: project}
}

// paragraph is a block as a client reads it from the file: a structural name
// that stays put when the wording moves, a property, and a translation.
func paragraph(name, text, translation string) *model.Block {
	b := model.NewBlock(name, text)
	b.Name = name
	b.Type = "paragraph"
	b.Translatable = true
	b.Properties = map[string]string{"level": "2"}
	if translation != "" {
		b.SetTargetText("nb", translation)
	}
	return b
}

// push sends every block it is handed, declaring them as the whole file in the
// order given, and returns the job id.
func (f *unchangedFixture) push(t *testing.T, blocks ...*model.Block) string {
	t.Helper()
	f.jobs++
	jobID := "job-unchanged-" + string(rune('a'+f.jobs))
	sent := make([]*pb.SyncBlock, 0, len(blocks))
	keys := make([]string, 0, len(blocks))
	for _, b := range blocks {
		sent = append(sent, venue.BlockToProto(b, unchangedItem))
		keys = append(keys, b.Name)
	}
	tree := venue.Tree{unchangedItem: venue.TreeItem{Path: unchangedItem, Keys: keys}}
	job := uploadPush(t, f.deps, jobID, f.project, sent, map[string]any{
		"scope": []string{"**"}, "tree": tree, "block_property_keys": []string{"level"},
	})
	require.NoError(t, ProcessSyncPushJobForTest(t.Context(), f.deps, job.ID))
	return jobID
}

// footprint is what the project's rows look like at one moment, to count what
// a push between two of them wrote.
type footprint struct {
	blocks       map[string]string // block id → xmin
	translations map[string]string // block id + locale → xmin
	history      int
	changeLog    int
	completed    int
	order        []string
}

func (f *unchangedFixture) footprint(t *testing.T) footprint {
	t.Helper()
	ctx := t.Context()
	db := f.deps.ContentStore.(*bstore.PostgresStore).SQLDB()
	fp := footprint{blocks: map[string]string{}, translations: map[string]string{}}

	rows, err := db.QueryContext(ctx,
		`SELECT id, xmin::text FROM blocks WHERE project_id=$1`, f.project)
	require.NoError(t, err)
	for rows.Next() {
		var id, xmin string
		require.NoError(t, rows.Scan(&id, &xmin))
		fp.blocks[id] = xmin
	}
	require.NoError(t, rows.Err())
	rows.Close()

	rows, err = db.QueryContext(ctx,
		`SELECT block_id || '/' || locale, xmin::text FROM translations WHERE project_id=$1`, f.project)
	require.NoError(t, err)
	for rows.Next() {
		var key, xmin string
		require.NoError(t, rows.Scan(&key, &xmin))
		fp.translations[key] = xmin
	}
	require.NoError(t, rows.Err())
	rows.Close()

	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM block_history WHERE project_id=$1`, f.project).Scan(&fp.history))
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM change_log WHERE project_id=$1`, f.project).Scan(&fp.changeLog))
	fp.completed = len(publishedOf(f.bus, platev.EventPushCompleted))
	fp.order = blockTexts(t, f.deps, f.project, unchangedItem)
	return fp
}

// rewritten counts the rows of before that after holds under another xmin.
func rewritten(before, after map[string]string) int {
	n := 0
	for key, xmin := range before {
		if now, ok := after[key]; ok && now != xmin {
			n++
		}
	}
	return n
}

// applied reads the record the push job stored when it applied.
func (f *unchangedFixture) applied(t *testing.T, jobID string) pushApplyRecord {
	t.Helper()
	raw, ok, err := f.deps.ContentStore.(*bstore.PostgresStore).PushApplied(t.Context(), jobID)
	require.NoError(t, err)
	require.True(t, ok)
	var rec pushApplyRecord
	require.NoError(t, json.Unmarshal(raw, &rec))
	return rec
}

func threeParagraphs() []*model.Block {
	return []*model.Block{
		paragraph("p1", "Install the tool.", "Installer verktøyet."),
		paragraph("p2", "Run the first command.", "Kjør den første kommandoen."),
		paragraph("p3", "Read the output.", "Les utdataene."),
	}
}

func TestARepushOfAnUnchangedProjectWritesNothing(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, threeParagraphs()...)
	before := f.footprint(t)
	require.Len(t, before.blocks, 3)
	require.Len(t, before.translations, 3)

	again := f.push(t, threeParagraphs()...)
	after := f.footprint(t)

	t.Logf("re-push of 3 unchanged blocks: %d block rows rewritten, %d translation rows rewritten, %d history rows, %d change log rows, %d push.completed events",
		rewritten(before.blocks, after.blocks), rewritten(before.translations, after.translations),
		after.history-before.history, after.changeLog-before.changeLog, after.completed-before.completed)

	assert.Zero(t, rewritten(before.blocks, after.blocks), "no block row is written")
	assert.Zero(t, rewritten(before.translations, after.translations), "no translation row is written")
	assert.Equal(t, before.history, after.history, "no block history row is appended")
	assert.Equal(t, before.changeLog, after.changeLog, "no change log row is appended")
	assert.Equal(t, before.completed, after.completed, "a push that changed nothing announces no content change")
	assert.Equal(t, before.order, after.order, "the order is the one the file declares")
	assert.Len(t, after.blocks, 3, "a block the push left as it was is not pruned")

	rec := f.applied(t, again)
	assert.Zero(t, rec.Stored)
	assert.Equal(t, 3, rec.Unchanged, "the push reports the blocks it carried as unchanged")
}

func TestAPushChangingOneBlockWritesOne(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, threeParagraphs()...)
	before := f.footprint(t)

	blocks := threeParagraphs()
	blocks[1] = paragraph("p2", "Run the first command.", "Kjør kommandoen.")
	again := f.push(t, blocks...)
	after := f.footprint(t)

	t.Logf("push changing one translation of 3 blocks: %d block rows rewritten, %d translation rows rewritten, %d history rows, %d change log rows",
		rewritten(before.blocks, after.blocks), rewritten(before.translations, after.translations),
		after.history-before.history, after.changeLog-before.changeLog)

	assert.Equal(t, 1, rewritten(before.blocks, after.blocks))
	assert.Equal(t, 1, rewritten(before.translations, after.translations))
	assert.Equal(t, before.history+1, after.history, "the changed translation has one history row")
	assert.Equal(t, before.changeLog+1, after.changeLog, "the changed translation has one change log row")
	assert.Equal(t, before.completed+1, after.completed)
	assert.Equal(t, before.order, after.order)

	rec := f.applied(t, again)
	assert.Equal(t, 1, rec.Stored)
	assert.Equal(t, 2, rec.Unchanged)
	assert.Equal(t, []string{unchangedItem}, rec.Items)
}

func TestAPushOmittingABlockStillPrunesIt(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, threeParagraphs()...)
	before := f.footprint(t)

	again := f.push(t, threeParagraphs()[:2]...)
	after := f.footprint(t)

	assert.Len(t, after.blocks, 2, "the block the file no longer has is pruned")
	assert.Equal(t, []string{"Install the tool.", "Run the first command."}, after.order)
	assert.Zero(t, rewritten(before.blocks, after.blocks), "the blocks the push kept are not written")
	assert.Equal(t, before.completed+1, after.completed, "a push that pruned a block announces the change")

	rec := f.applied(t, again)
	assert.Zero(t, rec.Stored)
	assert.Equal(t, 2, rec.Unchanged)
	assert.Equal(t, 1, rec.Pruned)
}

func TestAnUnchangedPushStillMovesABlock(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, threeParagraphs()...)
	before := f.footprint(t)

	blocks := threeParagraphs()
	blocks[0], blocks[2] = blocks[2], blocks[0]
	f.push(t, blocks...)
	after := f.footprint(t)

	assert.Equal(t, []string{"Read the output.", "Run the first command.", "Install the tool."}, after.order,
		"the declared order lands though no block was written")
	assert.Equal(t, before.history, after.history)
	assert.Equal(t, before.changeLog, after.changeLog)
}

func TestAPropertyOnlyChangeIsWritten(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, threeParagraphs()...)
	before := f.footprint(t)

	blocks := threeParagraphs()
	blocks[2].Properties["level"] = "3"
	again := f.push(t, blocks...)
	after := f.footprint(t)

	assert.Equal(t, 1, rewritten(before.blocks, after.blocks), "the block whose property moved is written")
	assert.Zero(t, rewritten(before.translations, after.translations))
	rows, err := f.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{
		ProjectID: f.project, Stream: "main", ItemName: unchangedItem,
	})
	require.NoError(t, err)
	levels := map[string]string{}
	for _, row := range rows {
		levels[row.SourceID] = row.Block.Properties["level"]
	}
	assert.Equal(t, map[string]string{"p1": "2", "p2": "2", "p3": "3"}, levels)

	rec := f.applied(t, again)
	assert.Equal(t, 1, rec.Stored)
	assert.Equal(t, 2, rec.Unchanged)
}

// The venue's settle stamp is the venue's record of what it judged, and the
// stored block keeps it when a push carries the same block without it. A stamp
// the push carries is never stored.
func TestAnUnchangedPushKeepsTheVenuesSettleStamp(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, threeParagraphs()...)
	cs := f.deps.ContentStore
	ctx := t.Context()

	rows, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.project, Stream: "main", ItemName: unchangedItem})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, row := range rows {
		row.Block.Properties[store.PropSettledRevision] = row.SourceRevision
	}
	res, err := cs.WriteBackBlocks(ctx, f.project, "main", rows)
	require.NoError(t, err)
	require.Equal(t, 3, res.Written)
	before := f.footprint(t)

	forged := threeParagraphs()
	for _, b := range forged {
		b.Properties[store.PropSettledRevision] = "r:0000000000000000"
	}
	again := f.push(t, forged...)
	after := f.footprint(t)

	assert.Zero(t, rewritten(before.blocks, after.blocks))
	rows, err = cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.project, Stream: "main", ItemName: unchangedItem})
	require.NoError(t, err)
	for _, row := range rows {
		assert.Equal(t, row.SourceRevision, row.Block.Properties[store.PropSettledRevision],
			"the stored stamp is the venue's, not the one the push carried")
	}
	assert.Equal(t, 3, f.applied(t, again).Unchanged)
}

// An approval carried on a block whose content the venue already holds is put
// to the review gate like any other. The refused approval becomes a proposal,
// and the block, which lands as the venue holds it, is not written.
func TestAnApprovalOnAnUnchangedBlockIsStillJudged(t *testing.T) {
	const item = "en.json"
	deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{}})
	db := deps.ContentStore.(*bstore.PostgresStore).SQLDB()

	require.NoError(t, governedPush{projectID: pid, actor: "u-writer", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello", false)}}.run(t, deps, "job-plain"))
	var xmin string
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT xmin::text FROM blocks WHERE project_id=$1`, pid).Scan(&xmin))

	require.NoError(t, governedPush{projectID: pid, actor: "u-writer", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello", true)}}.run(t, deps, "job-approve"))

	report := jobGovernance(t, deps, "push-job-approve")
	assert.Equal(t, []venue.ProposedApprovals{{Locale: sourceLang, Count: 1}}, report.Proposed,
		"the gate judged the approval and sent it for review")
	require.Len(t, openApprovals(t, deps, pid), 1)
	assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid))

	var now string
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT xmin::text FROM blocks WHERE project_id=$1`, pid).Scan(&now))
	assert.Equal(t, xmin, now, "the block lands as the venue holds it, so it is not written")
}

// An approval the gate accepts changes the stored source status, so the block
// is written though its content is the same.
func TestAnAcceptedApprovalOnAnUnchangedBlockIsWritten(t *testing.T) {
	const item = "en.json"
	deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{sourceLang: true}})
	require.NoError(t, governedPush{projectID: pid, actor: "u-reviewer", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello", false)}}.run(t, deps, "job-plain"))
	require.NoError(t, governedPush{projectID: pid, actor: "u-reviewer", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello", true)}}.run(t, deps, "job-approve"))
	assert.Equal(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))
}
