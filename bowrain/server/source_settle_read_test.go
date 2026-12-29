package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// settleReadStore is a PostgreSQL content store that records which blocks are
// read in full and the item of each original read, with a step to run just
// before and just after the originals are read.
type settleReadStore struct {
	*bstore.PostgresStore
	full, originals []string
	before, after   func()
}

func (s *settleReadStore) GetBlocks(ctx context.Context, q platstore.BlockQuery) ([]*venue.StoredBlock, error) {
	blocks, err := s.PostgresStore.GetBlocks(ctx, q)
	for _, sb := range blocks {
		s.full = append(s.full, sb.SourceID)
	}
	return blocks, err
}

func (s *settleReadStore) EachOriginal(ctx context.Context, q platstore.OriginalsQuery, fn func(*venue.StoredBlock, platstore.OriginalState) error) error {
	if s.before != nil {
		s.before()
	}
	err := s.PostgresStore.EachOriginal(ctx, q, func(sb *venue.StoredBlock, at platstore.OriginalState) error {
		s.originals = append(s.originals, sb.ItemName)
		return fn(sb, at)
	})
	if s.after != nil {
		s.after()
	}
	return err
}

// settleReadHarness is a server over a PostgreSQL store, with a workspace that
// forbids the word "account".
func settleReadHarness(t *testing.T) (*Server, *settleReadStore) {
	t.Helper()
	cs, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	store := &settleReadStore{PostgresStore: cs}
	s := &Server{ContentStore: store}
	forbidAccount(t, s)
	s.convergence = newConvergenceOrchestrator(s)
	return s, store
}

func forbidAccount(t *testing.T, s *Server) {
	t.Helper()
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), forbidsWord("c-account", "account", false)))
	s.wsStores = newWorkspaceStores()
	s.wsStores.termsFactory = func() terms.Store { return &testTermStore{tb} }
}

func settleReadProject(t *testing.T, cs platstore.ContentStore, id string) {
	t.Helper()
	require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{
		ID: id, Name: id, WorkspaceID: "ws-words", DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages: []model.LocaleID{"nb", "de"},
	}))
}

// translatedBlock is an original with a translation, another one in a tone of
// its own, and a finding of another check.
func translatedBlock(id, text string) *model.Block {
	b := model.NewBlock(id, text)
	b.Name, b.SourceLocale = id, model.LocaleEnglish
	b.SetTargetText("nb", "Tekst "+id)
	b.SetTargetEdition(model.EditionKey{Locale: "de", Tone: "formal"}, model.Edition{Runs: []model.Run{
		model.TextR("Der Text "), {Ph: &model.PlaceholderRun{ID: "1", Type: "jsx:var", Data: "{name}", Equiv: "name"}},
	}})
	b.SetAnno("note", &model.NoteAnnotation{Text: "Said of " + id})
	return b
}

// storedBySourceID are the blocks of a project's main stream, without the ids
// the store gave them.
func storedBySourceID(t *testing.T, cs platstore.ContentStore, projectID string) map[string]*model.Block {
	t.Helper()
	blocks, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(t, err)
	out := map[string]*model.Block{}
	for _, sb := range blocks {
		sb.Block.ID = ""
		out[sb.ItemName+"/"+sb.SourceID] = sb.Block
	}
	return out
}

// A pass over a stream leaves what a pass over each of its items leaves, which
// reads every block with its translations.
func TestSettleSource_IsTheSettlementOfEveryItem(t *testing.T) {
	stores := map[string]func(t *testing.T) *Server{
		"postgres": func(t *testing.T) *Server { s, _ := settleReadHarness(t); return s },
		"sqlite":   func(t *testing.T) *Server { s, _, _ := sourceFirstHarness(t); forbidAccount(t, s); return s },
	}
	texts := map[string]string{
		"clean": "Open the page.", "doubled": "Open the the page.", "blank": "  ", "forbidden": "Open the account page.",
		"changed": "Close the page.", "changed to forbidden": "Close the page.", "corrected": "Close the account page.",
		"approved": "Print the page.", "approved and changed": "Print the page.", "finding": "Save the page.", "code": "Hello",
	}
	edits := map[string]string{
		"changed": "Close this page.", "changed to forbidden": "Close the account page.", "corrected": "Close the profile page.",
		"approved and changed": "Print this page.",
	}
	seed := func(t *testing.T, cs platstore.ContentStore, project string, items []string) {
		settleReadProject(t, cs, project)
		for _, item := range items {
			var blocks []*model.Block
			for id, text := range texts {
				b := translatedBlock(id, text)
				switch id {
				case "code":
					b.SetSourceRuns([]model.Run{model.TextR("Hello "), {Ph: &model.PlaceholderRun{ID: "1", Type: "jsx:var", Data: "{name}", Equiv: "name"}}})
				case "finding":
					b.SetAnno(check.AnnotationKey, &check.FindingsAnnotation{Source: "import", Findings: []check.Finding{{Category: "style", Fails: true, Message: "Write it out"}}})
				}
				blocks = append(blocks, b)
			}
			kept := translatedBlock("not translatable", "x = 1")
			kept.Translatable = false
			require.NoError(t, cs.StoreItem(t.Context(), project, "main", &platstore.Item{Name: item, Format: "json"}))
			require.NoError(t, cs.StoreBlocksForItem(t.Context(), project, "main", item, append(blocks, kept)))
		}
	}
	change := func(t *testing.T, cs platstore.ContentStore, project string) {
		blocks, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: project, Stream: "main"})
		require.NoError(t, err)
		byItem := map[string][]*model.Block{}
		for _, sb := range blocks {
			if sb.SourceID == "approved" || sb.SourceID == "approved and changed" {
				setSourceStatus(sb.Block, model.SourceStatusEstablished)
			}
			if text, ok := edits[sb.SourceID]; ok {
				sb.Block.SetSourceText(text)
			}
			byItem[sb.ItemName] = append(byItem[sb.ItemName], sb.Block)
		}
		for _, changed := range byItem {
			require.NoError(t, cs.StoreBlocks(t.Context(), project, "main", changed))
		}
	}
	for name, open := range stores {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			items := []string{"a.json", "b.json"}
			seed(t, s.ContentStore, "p-stream", items)
			seed(t, s.ContentStore, "p-items", items)
			same := func(what string, settled, blocked int) {
				t.Helper()
				got, err := s.convergence.settleSource(t.Context(), "p-stream", "main")
				require.NoError(t, err)
				want, err := s.convergence.settleItems(t.Context(), "p-items", "main", items)
				require.NoError(t, err)
				assert.Equal(t, want, got, what)
				assert.Equal(t, settleResult{Settled: 2 * settled, BlockedOnSource: 2 * blocked, Total: 2 * len(texts), Level: model.TranslateAfterWritten}, got, what)
				assert.Equal(t, storedBySourceID(t, s.ContentStore, "p-items"), storedBySourceID(t, s.ContentStore, "p-stream"), what)
			}
			same("new texts", 10, 3)
			change(t, s.ContentStore, "p-stream")
			change(t, s.ContentStore, "p-items")
			same("changed texts", 1, 3)
			same("no change", 0, 3)
		})
	}
}

// A pass reads a text in full before it writes it, and only that text: a write
// compares every translation with the row it lands on. The translations and the
// annotations stay as they are.
func TestSettleSource_ReadsATextInFullBeforeItWritesIt(t *testing.T) {
	s, cs := settleReadHarness(t)
	ctx := t.Context()
	settleReadProject(t, cs, "p")
	require.NoError(t, cs.StoreItem(ctx, "p", "main", &platstore.Item{Name: "a.json", Format: "json"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, "p", "main", "a.json", []*model.Block{
		translatedBlock("one", "Open the page."), translatedBlock("two", "Close the page."), translatedBlock("three", "Print the page."),
	}))
	translations := func() map[string][]string {
		out := map[string][]string{}
		for id, b := range storedBySourceID(t, cs, "p") {
			for k, e := range b.EachEdition {
				if !b.IsSourceEdition(k) {
					out[id] = append(out[id], fmt.Sprintf("%+v %s", k, model.CanonicalRunsJSON(e.Runs)))
				}
			}
			note, ok := b.Anno("note")
			require.True(t, ok, id)
			said, err := json.Marshal(note)
			require.NoError(t, err)
			out[id] = append(out[id], string(said))
			slices.Sort(out[id])
		}
		return out
	}
	before := translations()
	require.Len(t, before["a.json/one"], 3)
	settles := func(want ...string) {
		t.Helper()
		cs.full = nil
		res, err := s.convergence.settleSource(ctx, "p", "main")
		require.NoError(t, err)
		assert.ElementsMatch(t, want, cs.full, "the texts read in full")
		assert.Equal(t, 3, res.Total)
		assert.Zero(t, res.BlockedOnSource)
		blocks, err := cs.PostgresStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p", Stream: "main"})
		require.NoError(t, err)
		for _, sb := range blocks {
			assert.True(t, platstore.SourceSettled(sb), "%s is settled at the wording it has", sb.SourceID)
		}
		assert.Equal(t, before, translations())
	}
	settles("one", "two", "three")
	settles()

	blocks, err := cs.PostgresStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p", Stream: "main"})
	require.NoError(t, err)
	for _, sb := range blocks {
		if sb.SourceID == "two" {
			sb.Block.SetSourceText("Close this page.")
			require.NoError(t, cs.StoreBlocks(ctx, "p", "main", []*model.Block{sb.Block}))
		}
	}
	settles("two")
	settles()
}

// A source-only document has no translation to hold, so its texts are in no
// count and it gets no job. It is settled all the same: an approval of a text
// ends when its wording changes, wherever the text is.
func TestSettleSource_CountsNoTextOfASourceOnlyCollection(t *testing.T) {
	s, cs := settleReadHarness(t)
	ctx := t.Context()
	settleReadProject(t, cs, "p")
	require.NoError(t, cs.CreateCollection(ctx, &platstore.Collection{ID: "notes", ProjectID: "p", Name: "notes", Kind: platstore.CollectionUploaded,
		ConnectorConfig: map[string]string{platstore.CollectionConfigSourceOnly: "true"}}))
	store := func(item, collection string, texts map[string]string) {
		require.NoError(t, cs.StoreItem(ctx, "p", "main", &platstore.Item{Name: item, Format: "json", CollectionID: collection}))
		var blocks []*model.Block
		for id, text := range texts {
			blocks = append(blocks, translatedBlock(id, text))
		}
		require.NoError(t, cs.StoreBlocksForItem(ctx, "p", "main", item, blocks))
	}
	store("app.json", "", map[string]string{"open": "Open the page.", "blank": " "})
	store("notes.json", "notes", map[string]string{"approved": "Print the page.", "forbidden": "Open the account page.", "empty": " "})
	edit := func(change func(b *model.Block)) {
		blocks, err := cs.PostgresStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p", Stream: "main"})
		require.NoError(t, err)
		for _, sb := range blocks {
			if sb.SourceID == "approved" {
				change(sb.Block)
				require.NoError(t, cs.StoreBlocks(ctx, "p", "main", []*model.Block{sb.Block}))
			}
		}
	}
	status := func() model.SourceStatus { return sourceStatusOf(storedBySourceID(t, cs, "p")["notes.json/approved"]) }

	want := settleResult{Settled: 1, BlockedOnSource: 1, Total: 2, Level: model.TranslateAfterWritten}
	res, err := s.convergence.settleSource(ctx, "p", "main")
	require.NoError(t, err)
	assert.Equal(t, want, res)
	assert.True(t, storedBySourceID(t, cs, "p")["notes.json/forbidden"].SourceFailing())
	proj, err := cs.GetProject(ctx, "p")
	require.NoError(t, err)
	est, err := jobs.EstimateConvergence(ctx, cs, nil, nil, s.sourceRules(proj), proj, "main")
	require.NoError(t, err)
	assert.Equal(t, jobs.SourceReadiness{Gate: model.TranslateAfterWritten, Total: 2, Ready: 1, Held: 1}, est.Source, "the run holds what the estimate said")

	want.Settled = 0
	for name, settle := range map[string]func() (settleResult, error){
		"the stream": func() (settleResult, error) { return s.convergence.settleSource(ctx, "p", "main") },
		"its items": func() (settleResult, error) {
			return s.convergence.settleItems(ctx, "p", "main", []string{"app.json", "notes.json"})
		},
		"once again": func() (settleResult, error) { return s.convergence.settleSource(ctx, "p", "main") },
	} {
		edit(func(b *model.Block) { setSourceStatus(b, model.SourceStatusEstablished) })
		require.Equal(t, model.SourceStatusEstablished, status(), name)
		edit(func(b *model.Block) { b.SetSourceText("Print this page, " + name) })
		res, err := settle()
		require.NoError(t, err)
		assert.Equal(t, want, res, name)
		assert.Equal(t, model.SourceStatusWritten, status(), name)
	}
}

// The gate reads the originals of the items it is asked about, and none of
// their translations.
func TestGateItemsBySource_ReadsTheOriginalsOfTheseItems(t *testing.T) {
	s, cs := settleReadHarness(t)
	ctx := t.Context()
	settleReadProject(t, cs, "p")
	for item, texts := range map[string][]string{
		"blank.json": {" ", "  "}, "mixed.json": {" ", "Open the page."}, "ready.json": {"Close the page."}, "other.json": {"Print the page."}, "none.json": nil,
	} {
		require.NoError(t, cs.StoreItem(ctx, "p", "main", &platstore.Item{Name: item, Format: "json"}))
		var blocks []*model.Block
		for i, text := range texts {
			blocks = append(blocks, translatedBlock(fmt.Sprintf("t%d", i), text))
		}
		require.NoError(t, cs.StoreBlocksForItem(ctx, "p", "main", item, blocks))
	}
	_, err := s.convergence.settleSource(ctx, "p", "main")
	require.NoError(t, err)

	cs.full, cs.originals = nil, nil
	ready, held, err := s.convergence.gateItemsBySource(ctx, "p", "main", []string{"ready.json", "blank.json", "none.json", "mixed.json"})
	require.NoError(t, err)
	assert.Equal(t, []string{"ready.json", "none.json", "mixed.json"}, ready)
	assert.Equal(t, []string{"blank.json"}, held)
	assert.Empty(t, cs.full)
	assert.ElementsMatch(t, []string{"blank.json", "blank.json", "mixed.json", "mixed.json", "ready.json"}, cs.originals)
}

// Texts change between the read of the originals and the read in full. Each is
// settled and counted as it is by then, and one that is gone counts for nothing.
func TestSettleSource_ATextChangedDuringThePassIsSettledAsItIs(t *testing.T) {
	s, cs := settleReadHarness(t)
	ctx := t.Context()
	settleReadProject(t, cs, "p")
	for _, item := range []string{"edited.json", "gone.json", "translated.json"} {
		require.NoError(t, cs.StoreItem(ctx, "p", "main", &platstore.Item{Name: item, Format: "json"}))
		require.NoError(t, cs.StoreBlocksForItem(ctx, "p", "main", item, []*model.Block{translatedBlock(item, "Open the page.")}))
	}
	cs.after = func() {
		require.NoError(t, cs.DeleteItem(ctx, "p", "main", "gone.json"))
		blocks, err := cs.PostgresStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p", Stream: "main"})
		require.NoError(t, err)
		for _, sb := range blocks {
			switch sb.ItemName {
			case "edited.json":
				sb.Block.SetSourceText("Open the account page.")
			case "translated.json":
				sb.Block.SetTargetText("nb", "En ny tekst")
			}
			require.NoError(t, cs.StoreBlocks(ctx, "p", "main", []*model.Block{sb.Block}))
		}
	}
	res, err := s.convergence.settleSource(ctx, "p", "main")
	require.NoError(t, err)
	assert.Equal(t, settleResult{Settled: 2, BlockedOnSource: 1, Total: 2, Level: model.TranslateAfterWritten}, res)

	blocks, err := cs.PostgresStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p", Stream: "main"})
	require.NoError(t, err)
	require.Len(t, blocks, 2)
	for _, sb := range blocks {
		assert.True(t, platstore.SourceSettled(sb), sb.ItemName)
		if sb.ItemName == "translated.json" {
			assert.Equal(t, "En ny tekst", sb.Block.TargetText("nb"))
		}
	}
}

// An item arrives in a new collection after the pass has read the rules. Its
// text is held to the voice of that collection.
func TestSettleSource_AnItemThatArrivesDuringThePassIsHeldToItsOwnRules(t *testing.T) {
	s, cs := settleReadHarness(t)
	s.VoiceStore = &editorFakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{"plain": {
		ID: "plain", Name: "Plain", Style: coreprofile.StyleRules{ProhibitedPatterns: []coreprofile.Pattern{{Regex: `(?i)\bsimply\b`, Fails: true}}},
	}}}
	settleReadProject(t, cs, "p")
	require.NoError(t, cs.StoreItem(t.Context(), "p", "main", &platstore.Item{Name: "a.json", Format: "json"}))
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), "p", "main", "a.json", []*model.Block{translatedBlock("one", "Simply open the page.")}))
	cs.before = func() {
		seedCheckPoint(t, cs, "p", "bound", "plain", "bound.txt", "Simply close the page.")
	}
	res, err := s.convergence.settleSource(t.Context(), "p", "main")
	require.NoError(t, err)
	assert.Equal(t, 2, res.Total)
	assert.Equal(t, 1, res.BlockedOnSource, "the text under the voice that avoids the word")
}

// What a pass over an unchanged stream costs the database does not grow with
// the texts of the stream.
func TestSettleSource_SendsTheSameStatementsForAnyNumberOfTexts(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	s := &Server{ContentStore: cs}
	s.convergence = newConvergenceOrchestrator(s)
	statements := func(texts int) int {
		project := fmt.Sprintf("p-%d", texts)
		settleReadProject(t, cs, project)
		blocks := make([]*model.Block, texts)
		for i := range blocks {
			blocks[i] = translatedBlock(fmt.Sprintf("b%d", i), fmt.Sprintf("Export report %d", i))
		}
		require.NoError(t, cs.StoreItem(t.Context(), project, "main", &platstore.Item{Name: "ui.json", Format: "json"}))
		require.NoError(t, cs.StoreBlocksForItem(t.Context(), project, "main", "ui.json", blocks))
		var res settleResult
		settle := func() {
			var err error
			res, err = s.convergence.settleSource(t.Context(), project, "main")
			require.NoError(t, err)
			assert.Equal(t, texts, res.Total)
		}
		settle()
		assert.Equal(t, texts, res.Settled)
		sent := pgtest.Queries(t, db, settle)
		assert.Zero(t, res.Settled)
		return len(sent)
	}
	assert.Equal(t, statements(2), statements(2*platstore.DefaultBlockBatch+1))
}
