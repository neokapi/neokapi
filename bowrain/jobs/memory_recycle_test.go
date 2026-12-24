package jobs

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storedBlock is a small helper to build a StoredBlock around a source-only
// model.Block, mirroring what the content store hands the worker.
func storedBlock(id, source string) *venue.StoredBlock {
	b := model.NewBlock(id, source)
	b.SourceLocale = "en"
	return &venue.StoredBlock{Block: b}
}

// seedMemoryEntry adds a single (en→fr) exact pair to the in-memory content memory.
func seedMemoryEntry(t *testing.T, tm memory.Store, source, target string) {
	t.Helper()
	require.NoError(t, tm.Add(t.Context(), memory.Entry{
		ID: "seed-" + source,
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: source}}},
			"fr": {{Text: &model.TextRun{Text: target}}},
		},
		HintSrcLang: "en",
	}))
}

// TestRecycleBlocks_FillsFromMemoryAndLeavesRemainder proves the content memory-first split
// (verification (a)): a convergence recycle pass fills the blocks that have an
// exact content-memory match and leaves only the genuinely-new blocks for AI.
func TestRecycleBlocks_FillsFromMemoryAndLeavesRemainder(t *testing.T) {
	ctx := t.Context()
	tm := memory.NewInMemoryStore()
	// "Hello" has a content-memory match; "Brand new string" does not.
	seedMemoryEntry(t, tm, "Hello", "Bonjour")

	blocks := []*venue.StoredBlock{
		storedBlock("b1", "Hello"),
		storedBlock("b2", "Brand new string"),
	}

	res, err := recycleBlocks(ctx, tm, blocks, "en", "fr", nil, nil)
	require.NoError(t, err)

	assert.Equal(t, 1, res.memoryCount, "one block should be filled from content memory")
	require.Len(t, res.filled, 1)
	require.Len(t, res.remainder, 1)

	assert.Equal(t, "b1", res.filled[0].ID)
	assert.Equal(t, "Bonjour", res.filled[0].TargetText("fr"), "Memory fill lands on the target")

	assert.Equal(t, "b2", res.remainder[0].ID, "only the unmatched block goes to AI")
	assert.Empty(t, res.remainder[0].TargetText("fr"))
}

// TestRecycleBlocks_SkipsAlreadyTranslated confirms a block that already carries
// a target is neither recycled nor sent to AI — it's already done.
func TestRecycleBlocks_SkipsAlreadyTranslated(t *testing.T) {
	ctx := t.Context()
	tm := memory.NewInMemoryStore()
	seedMemoryEntry(t, tm, "Hello", "Bonjour")

	done := storedBlock("b1", "Hello")
	done.Block.SetEdition(model.Variant("fr"), model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: "Salut"}}}})
	res, err := recycleBlocks(ctx, tm, []*venue.StoredBlock{done}, "en", "fr", nil, nil)
	require.NoError(t, err)
	assert.Zero(t, res.memoryCount)
	assert.Empty(t, res.filled)
	assert.Empty(t, res.remainder, "an already-translated block is excluded from both buckets")
}

// The locale helpers read the translations a block carries, never the edition
// it was read in, and take a locale's own edition before its tone and channel
// variants. Each lookup repeats so that an order-dependent choice shows.
func TestLocaleTargetHelpers(t *testing.T) {
	text := func(s string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: s}}} }
	b := storedBlock("b1", "Save").Block
	b.SetEdition(model.Variant("fr"), model.Edition{Runs: text("Enregistrer")})
	b.SetEdition(model.EditionKey{Locale: "fr", Tone: "formal"}, model.Edition{Runs: text("Veuillez enregistrer")})
	b.SetEdition(model.EditionKey{Locale: "fr", Channel: "short"}, model.Edition{Runs: text("Enreg.")})
	b.SetEdition(model.EditionKey{Locale: "de", Tone: "formal"}, model.Edition{Runs: text("Speichern Sie")})

	tests := []struct {
		name   string
		locale model.LocaleID
		has    bool
		want   string
	}{
		{"the locale's own edition", "fr", true, "Enregistrer"},
		{"a locale held only as a variant", "de", true, "Speichern Sie"},
		{"the language the block was read in", "en", false, ""},
		{"a locale the block lacks", "nb", false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for range 32 {
				assert.Equal(t, tc.has, hasLocaleTarget(b, tc.locale))
				assert.Equal(t, tc.want, model.RunsText(localeTargetRuns(b, tc.locale)))
			}
		})
	}
}

// TestPromoteDecisionsToMemory pins the corpus's one door in: an approval
// promotes its (source, target) pair, a rejection evicts it, and a decision
// blessing a translation the store no longer holds moves nothing in either
// direction. Nil memory and empty source locale are no-ops.
func TestPromoteDecisionsToMemory(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	tm := promotionMemory(t)

	projectID := "promote-project"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: "Promote"}))

	b := model.NewBlock("greeting", "Hello")
	b.SetEdition(model.Variant("fr"), model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}})
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{b}))

	approval := venue.UnitDecision{
		ItemName: "en.json", Unit: "greeting", Variant: "fr",
		ReviewState: "approved", Status: "established",
		Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
		DecidedBy: "reviewer@example.com",
	}
	promoted, evicted := PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{approval})
	assert.Equal(t, 1, promoted)
	assert.Zero(t, evicted)
	count, err := tm.Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	// Idempotent: the entry ID is content-derived, and a second approval of
	// the pair records its origin on the entry that holds it.
	promoted, _ = PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{approval})
	assert.Equal(t, 1, promoted, "re-promotion records the approval on the same row")
	count, err = tm.Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	// A stale decision (blesses a different translation) moves nothing.
	stale := approval
	stale.Revision = frRevision("Salut")
	promoted, evicted = PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{stale})
	assert.Zero(t, promoted)
	assert.Zero(t, evicted)

	// A rejection evicts the pair it condemns.
	rejection := approval
	rejection.ReviewState = "rejected"
	rejection.Status = "draft"
	_, evicted = PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{rejection})
	assert.Equal(t, 1, evicted)
	count, err = tm.Count(ctx)
	require.NoError(t, err)
	assert.Zero(t, count, "rejected wording no origin still holds leaves the corpus")

	// Disabled paths are no-ops, never panics.
	p, e := PromoteDecisionsToMemory(ctx, deps.ContentStore, nil, projectID, "main", "en", []venue.UnitDecision{approval})
	assert.Zero(t, p+e)
	p, e = PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "", []venue.UnitDecision{approval})
	assert.Zero(t, p+e)
}

// TestRecycleBlocks_FillsUnambiguousLeavesAmbiguous pins the fill policy the
// platform inherits from the one framework recycle tool: a clean exact match
// pre-fills, but an ambiguous exact — the same source with two differing stored
// targets — is left for review rather than filled by an arbitrary pick. Filling
// one of two disagreeing targets unattended was exactly the unattributable fill
// the consolidation removes; the block goes to the AI remainder instead.
func TestRecycleBlocks_FillsUnambiguousLeavesAmbiguous(t *testing.T) {
	ctx := t.Context()
	tm := memory.NewInMemoryStore()

	// b1: a single unambiguous exact match.
	seedMemoryEntry(t, tm, "Hello", "Bonjour")

	// b2: two exact matches with differing targets → demoted and flagged
	// ambiguous, so the tool records both as candidates but fills neither.
	seedMemoryEntry(t, tm, "Goodbye", "Au revoir")
	require.NoError(t, tm.Add(ctx, memory.Entry{
		ID: "seed-Goodbye-alt",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Goodbye"}}},
			"fr": {{Text: &model.TextRun{Text: "Adieu"}}},
		},
		HintSrcLang: "en",
	}))

	blocks := []*venue.StoredBlock{
		storedBlock("b1", "Hello"),
		storedBlock("b2", "Goodbye"),
	}

	// minScore 0 → the default fuzzy floor.
	res, err := recycleBlocks(ctx, tm, blocks, "en", "fr", nil, nil)
	require.NoError(t, err)

	require.Len(t, res.filled, 1, "the unambiguous exact match fills")
	assert.Equal(t, "b1", res.filled[0].ID)
	assert.Equal(t, "Bonjour", res.filled[0].TargetText("fr"))

	require.Len(t, res.remainder, 1, "the ambiguous exact is left for review, not filled by an arbitrary pick")
	assert.Equal(t, "b2", res.remainder[0].ID)
	assert.Empty(t, res.remainder[0].TargetText("fr"))
}

// promotionMemory is the workspace content memory the promotion writes in
// production: the Bowrain PostgreSQL store, on a database of its own.
func promotionMemory(t *testing.T) *bmemory.PostgresStore {
	t.Helper()
	tm, err := bmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), "ws-promote")
	require.NoError(t, err)
	return tm
}

// Two projects that approve the same pair share its entry, and the entry names
// the first. Each reads the pair as its own text's earlier version, under the
// rules it approved it by, and a project that holds the same key and approved
// nothing reads none. German is approved last, and French still finds its own.
func TestPromotionGivesEachProjectItsEarlierVersion(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	tm := promotionMemory(t)
	text := map[string]string{"fr": "Bonjour", "de": "Hallo"}
	for _, project := range []string{"docs", "app"} {
		b := model.NewBlock("greeting", "Hello")
		b.SetTargetText("fr", text["fr"])
		b.SetTargetText("de", text["de"])
		require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: project, Name: project}))
		require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, project, "main", "en.json", []*model.Block{b}))
		for _, language := range []string{"fr", "de"} {
			promoted, _ := PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, project, "main", "en", []venue.UnitDecision{{
				ItemName: "en.json", Unit: "greeting", Variant: language,
				ReviewState: "approved", Status: "established",
				Revision: store.VariantRevision(language, []model.Run{model.TextR(text[language])}), Basis: srcRevision("Hello"),
				DecidedBy: "reviewer@example.com", GoverningFingerprint: "fp-" + project,
			}})
			require.Equal(t, 1, promoted)
		}
	}
	count, err := tm.Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, count, "one entry for each pair")
	for language, want := range text {
		ask := func(project string) []memory.Version {
			got, err := tm.Versions(ctx, memory.VersionQuery{Unit: "greeting", Project: project, Locale: model.LocaleID(language), Limit: 1}, "")
			require.NoError(t, err)
			return got
		}
		for _, project := range []string{"docs", "app"} {
			require.Len(t, ask(project), 1, "%s %s", project, language)
			assert.Equal(t, want, ask(project)[0].Entry.VariantText(model.LocaleID(language)))
		}
		assert.Equal(t, "fp-app", ask("app")[0].ContextFingerprint, "from its own approval")
		assert.Empty(t, ask("site"))
	}
}

// TestPromotionKeepsAPersonsEdit is the first of the two ways the promotion
// lost a person's work. It keys an entry by its (source, target) pair, and a
// person's edit of the entry kept the key while changing the target. The next
// promotion of the same approval (every push replays the decisions) wrote the
// approved pair back over the edit.
func TestPromotionKeepsAPersonsEdit(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	tm := promotionMemory(t)

	projectID := "promote-edit"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: "Promote"}))
	b := model.NewBlock("greeting", "Hello")
	b.SetEdition(model.Variant("fr"), model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}})
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{b}))
	approval := venue.UnitDecision{
		ItemName: "en.json", Unit: "greeting", Variant: "fr",
		ReviewState: "approved", Status: "established",
		Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
		DecidedBy: "reviewer@example.com",
	}
	promoted, _ := PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{approval})
	require.Equal(t, 1, promoted)
	entries, err := tm.Entries(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1)

	// A person changes the target of the promoted entry, as the editor's
	// content-memory page writes it.
	edited := entries[0]
	edited.Variants["fr"] = []model.Run{{Text: &model.TextRun{Text: "Salut"}}}
	require.NoError(t, tm.Add(ctx, edited))

	_, _ = PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{approval})

	kept, ok, err := tm.GetEntry(ctx, edited.ID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "Salut", kept.VariantText("fr"), "a promotion never writes over a person's edit")
}

// An approval of a pair is recorded only on an entry that still holds the
// pair: an entry under the pair's id whose text a person changed is theirs,
// and it neither takes the approval's text nor carries the approval as if it
// had approved that text.
func TestPromotionDoesNotClaimAnEntryWhoseTextChanged(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	tm := promotionMemory(t)

	projectID := "promote-claim"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: "Promote"}))
	b := model.NewBlock("greeting", "Hello")
	b.SetEdition(model.Variant("fr"), model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}})
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{b}))

	hello := []model.Run{{Text: &model.TextRun{Text: "Hello"}}}
	bonjour := []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}
	entryID := memoryEntryID("en", "fr", hello, bonjour)
	require.NoError(t, tm.Add(ctx, memory.Entry{
		ID:          entryID,
		Variants:    map[model.LocaleID][]model.Run{"en": hello, "fr": {{Text: &model.TextRun{Text: "Salut"}}}},
		HintSrcLang: "en",
		Origins:     []memory.Origin{{Source: bmemory.OriginPerson, Key: "alice"}},
	}))

	approval := venue.UnitDecision{
		ItemName: "en.json", Unit: "greeting", Variant: "fr",
		ReviewState: "approved", Status: "established",
		Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
		DecidedBy: "reviewer@example.com",
	}
	promoted, _ := PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{approval})
	assert.Zero(t, promoted)

	got, ok, err := tm.GetEntry(ctx, entryID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "Salut", got.VariantText("fr"))
	for _, o := range got.Origins {
		assert.NotEqual(t, promotionOrigin, o.Source, "the approval is not recorded on text it did not approve")
	}
}

// Two editions of one language with the same wording share a memory pair,
// and each approval holds its own origin on it: rejecting one edition leaves
// the other's approval in the corpus. An origin written before origins named
// their edition is the language's own edition's.
func TestPromotionKeepsEachEditionsApproval(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	tm := promotionMemory(t)
	projectID := "promote-editions"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: "Editions"}))

	bonjour := []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}
	toned := model.EditionKey{Locale: "fr", Tone: "x"}
	b := model.NewBlock("greeting", "Hello")
	b.SetEdition(model.Variant("fr"), model.Edition{Runs: bonjour})
	b.SetEdition(toned, model.Edition{Runs: bonjour})
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{b}))

	decide := func(variant, state string) venue.UnitDecision {
		return venue.UnitDecision{
			ItemName: "en.json", Unit: "greeting", Variant: variant, ReviewState: state,
			Revision: store.VariantRevision(variant, bonjour), Basis: srcRevision("Hello"),
			DecidedBy: "reviewer@example.com",
		}
	}
	apply := func(ds ...venue.UnitDecision) {
		PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", ds)
	}
	count := func() int {
		n, err := tm.Count(ctx)
		require.NoError(t, err)
		return n
	}

	apply(decide("fr", "approved"), decide("fr;tone=x", "approved"))
	require.Equal(t, 1, count(), "one pair, approved under both editions")
	apply(decide("fr;tone=x", "rejected"))
	assert.Equal(t, 1, count(), "rejecting the toned edition leaves the fr approval")
	apply(decide("fr", "rejected"))
	assert.Zero(t, count(), "and rejecting fr too leaves no approval")

	// An origin keyed by the unit alone belongs to the language's own edition.
	apply(decide("fr;tone=x", "approved"))
	_, err := promote(ctx, tm, memory.Entry{
		ID:          memoryEntryID("en", "fr", []model.Run{model.TextR("Hello")}, bonjour),
		Variants:    map[model.LocaleID][]model.Run{"en": {model.TextR("Hello")}, "fr": bonjour},
		HintSrcLang: "en",
		Origins:     []memory.Origin{{Source: promotionOrigin, Key: "greeting", AddedBy: "reviewer@example.com"}},
	})
	require.NoError(t, err)
	apply(decide("fr;tone=x", "rejected"))
	assert.Equal(t, 1, count(), "the unit-only origin is the fr edition's, and stays")
	apply(decide("fr", "rejected"))
	assert.Zero(t, count(), "rejecting fr removes it")
}
