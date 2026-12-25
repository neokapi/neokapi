package jobs

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	sqlmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	fw "github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func linkRuns(before, words, address string) []model.Run {
	return []model.Run{
		model.TextR(before),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: "[", Attrs: map[string]string{model.AttrHref: address}}),
		model.TextR(words),
		{PcClose: &model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "](" + address + ")"}},
	}
}

const (
	oldAddress = "https://a.example/old"
	newAddress = "https://a.example/new"
)

// linkMemory holds one translation, approved with the old address.
func linkMemory(t *testing.T) fw.Store {
	t.Helper()
	tm := recycleMemoryFixture(t)
	require.NoError(t, tm.Add(t.Context(), fw.Entry{ID: "link", HintSrcLang: "en", Variants: map[model.LocaleID][]model.Run{
		"en": linkRuns("Read ", "the guide", oldAddress),
		"nb": linkRuns("Les ", "guiden", oldAddress),
	}}))
	return tm
}

// staleUnit is a stored block with the given source, whose translation was
// made from an earlier one, and the ledger that says so.
func staleUnit(source, target []model.Run, verdict string) (*venue.StoredBlock, decisionLedger) {
	b := &model.Block{ID: "row", Translatable: true, SourceLocale: "en"}
	b.SetSourceRuns(source)
	b.SetTargetRuns("nb", target)
	sb := &venue.StoredBlock{Block: b, ItemName: "page.md", SourceID: "p", SourceRevision: "r:now"}
	return sb, decisionLedger{
		decisionUnitKey{item: "page.md", unit: "p", variant: "nb"}: ledgerRecord{UnitDecision: venue.UnitDecision{Basis: "r:before", ReviewState: verdict}},
	}
}

// A text whose link alone changed is answered by the memory, with its own
// link, and is no work for the translator. The batched reads and a memory
// asked block by block give the same answer.
func TestRecycleAnswersATextWhoseLinkChanged(t *testing.T) {
	tm := linkMemory(t)
	for name, corpus := range map[string]fw.Store{"batched": tm, "block by block": struct{ fw.Store }{tm}} {
		t.Run(name, func(t *testing.T) {
			sb, ledger := staleUnit(linkRuns("Read ", "the guide", newAddress), linkRuns("Les ", "guiden", oldAddress), "")
			res, err := recycleBlocks(t.Context(), corpus, []*venue.StoredBlock{sb}, "en", "nb", ledger, nil)
			require.NoError(t, err)
			assert.Empty(t, res.remainder)
			require.Len(t, res.filled, 1)
			assert.Equal(t, linkRuns("Les ", "guiden", newAddress), localeTargetRuns(res.filled[0], "nb"))
			ed, _ := res.filled[0].TargetEdition("nb")
			assert.Equal(t, model.Status(model.TargetStatusDraft), ed.Status)
		})
	}
}

// What the memory covers, which a pull request's comment shows, is the same
// pass. It is told for each block, also when the blocks of two files share an id.
func TestMemoryCoverageCountsATextWithAnotherLink(t *testing.T) {
	text := func(runs []model.Run) *model.Block {
		b := &model.Block{ID: "row", Translatable: true, SourceLocale: "en"}
		b.SetSourceRuns(runs)
		return b
	}
	blocks := []*model.Block{
		text(linkRuns("Write ", "the guide", newAddress)), text(linkRuns("Read ", "the guide", newAddress)), nil,
	}
	covered, err := MemoryCoverage(t.Context(), linkMemory(t), nil, &store.Project{ID: "p", DefaultSourceLanguage: "en"}, blocks, "nb")
	require.NoError(t, err)
	assert.Equal(t, []bool{false, true, false}, covered)
	assert.Equal(t, "row", blocks[1].ID)
}

// The wording the block already holds answers a unit whose source moved, and
// does not answer one a reviewer turned down.
func TestRecycleOfTheWordingTheBlockHolds(t *testing.T) {
	tm := linkMemory(t)
	source, target := linkRuns("Read ", "the guide", oldAddress), linkRuns("Les ", "guiden", oldAddress)
	for _, tc := range []struct {
		name, verdict string
		filled        bool
	}{
		{name: "the source moved", filled: true},
		{name: "turned down", verdict: venue.ReviewStateRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sb, ledger := staleUnit(source, target, tc.verdict)
			res, err := recycleBlocks(t.Context(), tm, []*venue.StoredBlock{sb}, "en", "nb", ledger, nil)
			require.NoError(t, err)
			if tc.filled {
				assert.Len(t, res.filled, 1)
				return
			}
			require.Len(t, res.remainder, 1)
			assert.Equal(t, target, localeTargetRuns(res.remainder[0], "nb"), "the translator sees the translation it is to replace")
		})
	}
}

// Every project of a workspace shares its content memory. A translation
// approved in one project reaches the same words in another with the link of
// that other text, as a draft.
func TestRecycleOnlyJobKeepsTheLinksOfItsProject(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	const wsSlug, other = "two-projects", "proj-2"
	storekeytest.Workspace(t, f.db, "ws-1", wsSlug)
	f.deps.MemoryResolver = MemoryResolverFunc(func(workspaceID string) (fw.Store, error) {
		return sqlmemory.NewPostgresStoreFromDB(f.db, storekeytest.Of(t, f.db, workspaceID))
	})
	require.NoError(t, f.deps.ContentStore.CreateProject(ctx, &store.Project{
		ID: other, Name: "Other", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
	}))
	page := func(projectID, address string, french []model.Run) {
		b := model.NewBlock("p1", "")
		b.SetSourceRuns(linkRuns("Read ", "the guide", address))
		if french != nil {
			b.SetTargetRuns("fr", french)
		}
		require.NoError(t, f.deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "page.md", []*model.Block{b}))
	}
	stored := func(projectID string) *venue.StoredBlock {
		rows, err := f.deps.ContentStore.GetBlocks(ctx, store.BlockQuery{ProjectID: projectID, Stream: "main", ItemName: "page.md"})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}
	page(other, oldAddress, linkRuns("Lire ", "le guide", oldAddress))
	page(f.projectID, newAddress, nil)

	tm, err := f.deps.MemoryResolver.GetMemory("ws-1")
	require.NoError(t, err)
	approved := stored(other)
	promoted, _ := PromoteDecisionsToMemory(ctx, f.deps.ContentStore, tm.(PromotionMemory), other, "main", "en", []venue.UnitDecision{{
		ItemName: "page.md", Unit: approved.SourceID, Variant: "fr", ReviewState: venue.ReviewStateApproved,
		Status:   string(model.TargetStatusEstablished),
		Revision: store.TargetRevision(approved, "fr"), Basis: approved.SourceRevision, DecidedBy: "reviewer@example.com",
	}})
	require.Equal(t, 1, promoted)

	job := &TranslationJob{
		ID: "job-links", WorkspaceSlug: wsSlug, WorkspaceID: "ws-1", ProjectID: f.projectID, ItemName: "page.md",
		TargetLocale: "fr", Status: StatusQueued, RecycleOnly: true,
	}
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	require.NoError(t, processJobWithDeps(ctx, f.deps, job.ID))
	got, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, got.ViaMemory, got.Error)

	ed, ok := stored(f.projectID).Block.TargetEdition("fr")
	require.True(t, ok)
	assert.Equal(t, linkRuns("Lire ", "le guide", newAddress), ed.Runs)
	assert.Equal(t, model.Status(model.TargetStatusDraft), ed.Status)
	assert.Equal(t, linkRuns("Lire ", "le guide", oldAddress), stored(other).Block.TargetRuns("fr"), "the approved text keeps its own")
}

// A pass runs over a block without its translation, and the block names the
// same editions of its document afterwards. The one the pass filled stays
// native: the document has a place for it. One the document never held does
// not become native, whoever filled it. No reader depends on where a
// translation stands in the list after the edition the block was read in.
func TestRecycleKeepsTheEditionsOfTheDocument(t *testing.T) {
	nb, nbShort, de := model.Variant("nb"), model.EditionKey{Locale: "nb", Channel: "short"}, model.Variant("de")
	block := func(native ...model.EditionKey) *model.Block {
		b := &model.Block{ID: "row", Translatable: true, SourceLocale: "en"}
		b.SetSourceRuns([]model.Run{model.TextR("Hello")})
		for _, key := range []model.EditionKey{nb, nbShort, de} {
			b.SetEdition(key, model.Edition{Runs: []model.Run{model.TextR("old " + string(key.Locale) + key.Channel)}})
		}
		for _, key := range native {
			b.MarkNative(key)
		}
		return b
	}
	for name, tc := range map[string]struct {
		native []model.EditionKey
		// fills says that the pass puts a translation on the block.
		fills bool
	}{
		"nothing filled":                         {native: []model.EditionKey{nb, nbShort, de}},
		"filled":                                 {native: []model.EditionKey{nb, nbShort, de}, fills: true},
		"filled, and the document holds another": {native: []model.EditionKey{de}, fills: true},
		"filled, and the document holds none":    {fills: true},
	} {
		t.Run(name, func(t *testing.T) {
			b := block(tc.native...)
			before := b.NativeEditions()
			held := takeTargets(b, "nb")
			assert.False(t, b.HasTarget("nb"))
			want := "old nb"
			if tc.fills {
				want = "new"
				b.SetTargetRuns("nb", []model.Run{model.TextR(want)})
			}
			held.putBack(b)

			assert.Equal(t, before[0], b.NativeEditions()[0], "the edition the block was read in")
			assert.ElementsMatch(t, before, b.NativeEditions())
			assert.Equal(t, want, b.TargetText("nb"))
			short, _ := b.Edition(nbShort)
			assert.Equal(t, "old nbshort", model.RunsText(short.Runs))
			assert.Equal(t, "old de", b.TargetText("de"))
		})
	}
}
