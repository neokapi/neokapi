package server

import (
	"context"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/bowrain/billing"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// balanceBillingStore is a mockBillingStore with a fixed spendable balance, so
// the estimate's credit math can be exercised without Postgres.
type balanceBillingStore struct {
	*mockBillingStore
	balance int64
}

func (b balanceBillingStore) CheckCredits(context.Context, string) (int64, error) {
	return b.balance, nil
}

// TestConvergenceEstimate_SourceHeldVsReady proves the pre-flight estimate
// splits source blocks by the gate — held (below the gate) never counts toward
// the translation estimate — and that the per-locale pending work is computed
// over the READY source only. No AI provider is configured on the harness, so
// the estimate is provably provider-free.
func TestConvergenceEstimate_SourceHeldVsReady(t *testing.T) {
	s, cs, _ := sourceFirstHarness(t)
	mkProject(t, cs, "p", nil) // default gate = written
	// Two ready blocks, one settled and one no run has read, and one blank block
	// that settling holds, all untranslated.
	storeSourceItem(t, cs, "p", "a.json",
		srcBlk{"ready1", "A well-formed sentence.", model.SourceStatusWritten},
		srcBlk{"ready2", "Another ready sentence.", model.SourceStatusNew},
		srcBlk{"held1", "   ", model.SourceStatusNew})

	proj, err := cs.GetProject(t.Context(), "p")
	require.NoError(t, err)

	view, err := s.convergence.buildConvergenceEstimate(t.Context(), proj, "")
	require.NoError(t, err)

	// Source readiness: 3 total, 2 ready, 1 held on the default `written` gate.
	assert.Equal(t, model.TranslateAfterWritten, view.Source.Gate)
	assert.Equal(t, 3, view.Source.Total)
	assert.Equal(t, 2, view.Source.Ready)
	assert.Equal(t, 1, view.Source.Held)

	// Translation work is over the READY source only (fr is the single target).
	require.Len(t, view.Locales, 1)
	fr := view.Locales[0]
	assert.Equal(t, string(model.LocaleFrench), fr.Locale)
	assert.Equal(t, 2, fr.Pending, "only the 2 ready blocks are pending; the held block is excluded")
	assert.Equal(t, 2, fr.ViaAI, "no content memory → all pending is AI work")
	assert.Equal(t, 0, fr.ViaMemory)
	assert.Greater(t, fr.TokenEstimate, 0, "the AI remainder has a non-zero token estimate")

	// Totals roll up the single locale.
	assert.Equal(t, 2, view.Totals.Pending)
	assert.Equal(t, 2, view.Totals.ViaAI)

	// No billing store configured → no credit line (self-hosted path).
	assert.Nil(t, view.Credits)
}

// TestConvergenceEstimate_GateNone_NoHold: the opt-out admits every block, so
// nothing is held and the estimate covers the whole corpus.
func TestConvergenceEstimate_GateNone_NoHold(t *testing.T) {
	s, cs, _ := sourceFirstHarness(t)
	mkProject(t, cs, "p", map[string]string{"translate_after": "none"})
	storeSourceItem(t, cs, "p", "a.json",
		srcBlk{"b1", "One.", model.SourceStatusNew},
		srcBlk{"b2", "Two.", model.SourceStatusNew})

	proj, err := cs.GetProject(t.Context(), "p")
	require.NoError(t, err)

	view, err := s.convergence.buildConvergenceEstimate(t.Context(), proj, "")
	require.NoError(t, err)

	assert.Equal(t, model.TranslateAfterNone, view.Source.Gate)
	assert.Equal(t, 2, view.Source.Total)
	assert.Equal(t, 2, view.Source.Ready)
	assert.Equal(t, 0, view.Source.Held, "gate none holds nothing")
	require.Len(t, view.Locales, 1)
	assert.Equal(t, 2, view.Locales[0].Pending)
}

// TestConvergenceEstimate_AllHeld_NoTranslationWork: when every source block is
// below the gate, the estimate reports the hold and no per-locale work — the
// "settle your source first" case.
func TestConvergenceEstimate_AllHeld_NoTranslationWork(t *testing.T) {
	s, cs, _ := sourceFirstHarness(t)
	// Source is translated once a person approves it, and nobody has.
	mkProject(t, cs, "p", map[string]string{"translate_after": "established"})
	storeSourceItem(t, cs, "p", "a.json",
		srcBlk{"h1", "Held.", model.SourceStatusNew},
		srcBlk{"h2", "Also held.", model.SourceStatusWritten})

	proj, err := cs.GetProject(t.Context(), "p")
	require.NoError(t, err)

	view, err := s.convergence.buildConvergenceEstimate(t.Context(), proj, "")
	require.NoError(t, err)

	assert.Equal(t, 2, view.Source.Held)
	assert.Equal(t, 0, view.Source.Ready)
	assert.Empty(t, view.Locales, "no ready source → no translation work to estimate")
	assert.Equal(t, 0, view.Totals.Pending)
}

// TestConvergenceEstimate_ExcludesTranslatedReady: a ready block that already
// has a target for the locale is not pending — the estimate counts only work
// that remains.
func TestConvergenceEstimate_ExcludesTranslatedReady(t *testing.T) {
	s, cs, _ := sourceFirstHarness(t)
	mkProject(t, cs, "p", nil)

	// One ready block already translated to fr, one ready block pending.
	done := model.NewBlock("done", "Already translated.")
	setSourceStatus(done, model.SourceStatusWritten)
	done.SetTargetText(model.LocaleFrench, "Déjà traduit.")
	pending := model.NewBlock("pending", "Still pending.")
	setSourceStatus(pending, model.SourceStatusWritten)
	require.NoError(t, cs.StoreItem(t.Context(), "p", "main", &platstore.Item{ProjectID: "p", Name: "a.json", Format: "json"}))
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), "p", "main", "a.json", []*model.Block{done, pending}))

	proj, err := cs.GetProject(t.Context(), "p")
	require.NoError(t, err)

	view, err := s.convergence.buildConvergenceEstimate(t.Context(), proj, "")
	require.NoError(t, err)

	assert.Equal(t, 2, view.Source.Ready)
	require.Len(t, view.Locales, 1)
	assert.Equal(t, 1, view.Locales[0].Pending, "the already-translated block is not pending")
}

// TestConvergenceEstimate_Credits: with a billing store and a workspace, the
// estimate prices the AI remainder (1 token ≈ 1 credit) and reports whether the
// balance covers it. A balance below the cost yields covers_all_ai=false and a
// partial coverage count.
func TestConvergenceEstimate_Credits(t *testing.T) {
	s, cs, _ := sourceFirstHarness(t)
	require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{
		ID: "p", Name: "p", DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages: []model.LocaleID{model.LocaleFrench},
		WorkspaceID:     "ws-1",
	}))
	storeSourceItem(t, cs, "p", "a.json",
		srcBlk{"r1", "A ready sentence to translate.", model.SourceStatusWritten},
		srcBlk{"r2", "Another ready sentence to translate.", model.SourceStatusWritten})

	proj, err := cs.GetProject(t.Context(), "p")
	require.NoError(t, err)

	// Balance below the estimated cost → partial coverage.
	s.BillingStore = balanceBillingStore{mockBillingStore: &mockBillingStore{}, balance: 1}
	view, err := s.convergence.buildConvergenceEstimate(t.Context(), proj, "")
	require.NoError(t, err)
	require.NotNil(t, view.Credits, "billing configured → a credit line is returned")
	assert.Equal(t, int64(1), view.Credits.Balance)
	assert.Greater(t, view.Credits.EstimatedCredits, int64(1))
	assert.False(t, view.Credits.CoversAllAI, "a balance below the cost does not cover all AI work")

	// A workspace that used more credits than it had has none for any text.
	s.BillingStore = balanceBillingStore{mockBillingStore: &mockBillingStore{}, balance: -5000}
	view, err = s.convergence.buildConvergenceEstimate(t.Context(), proj, "")
	require.NoError(t, err)
	require.NotNil(t, view.Credits)
	assert.Equal(t, int64(-5000), view.Credits.Balance)
	assert.False(t, view.Credits.CoversAllAI)
	assert.Zero(t, view.Credits.CoversAIUnits)

	// A generous balance covers everything.
	s.BillingStore = balanceBillingStore{mockBillingStore: &mockBillingStore{}, balance: 1_000_000}
	view, err = s.convergence.buildConvergenceEstimate(t.Context(), proj, "")
	require.NoError(t, err)
	require.NotNil(t, view.Credits)
	assert.True(t, view.Credits.CoversAllAI)
	assert.False(t, view.Credits.Unlimited)

	// A workspace without a limit has the largest allowance less what it used,
	// and the credits of its trial.
	s.BillingStore = balanceBillingStore{mockBillingStore: &mockBillingStore{}, balance: billing.UnlimitedCredits - 40_000_000 + billing.FreeTrialGrantCredits}
	view, err = s.convergence.buildConvergenceEstimate(t.Context(), proj, "")
	require.NoError(t, err)
	require.NotNil(t, view.Credits)
	assert.True(t, view.Credits.Unlimited)
	assert.True(t, view.Credits.CoversAllAI)
	assert.Positive(t, view.Credits.EstimatedCredits)
}

// TestConvergenceEstimate_CountsTheTextsARunHandsOut compares the estimate with
// the run that follows it, in a project with a collection that is translated, a
// source-only one, an item in none and a text in no item.
func TestConvergenceEstimate_CountsTheTextsARunHandsOut(t *testing.T) {
	h := newOutageHarness(t)
	ctx := t.Context()
	p := &platstore.Project{Name: "handed-out", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr", "de"}}
	require.NoError(t, h.cs.CreateProject(ctx, p))
	for name, config := range map[string]map[string]string{"app": nil, "notes": {platstore.CollectionConfigSourceOnly: "true"}} {
		require.NoError(t, h.cs.CreateCollection(ctx, &platstore.Collection{ID: name, ProjectID: p.ID, Name: name, Kind: platstore.CollectionUploaded, ConnectorConfig: config}))
	}
	text := func(name, source string) *model.Block { return model.NewBlock(name, source) }
	translated := text("app.1", "Close the export settings")
	translated.SetTargetText("fr", "Fermez les paramètres d'exportation")
	for item, blocks := range map[string][]*model.Block{
		"app.json":   {text("app.0", "Open the export settings"), translated, text("app.2", " ")},
		"notes.json": {text("notes.0", "Remember the export"), text("notes.1", "Tidy the export"), text("notes.2", " ")},
		"loose.json": {text("loose.0", "Print the report")},
	} {
		collection := strings.TrimSuffix(item, ".json")
		if collection == "loose" {
			collection = ""
		}
		require.NoError(t, h.cs.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: item, Format: "json", CollectionID: collection}))
		require.NoError(t, h.cs.StoreBlocksForItem(ctx, p.ID, "main", item, blocks))
	}
	require.NoError(t, h.cs.StoreBlocks(ctx, p.ID, "main", []*model.Block{text("adrift", "A text in no item")}))
	// targets counts the translations by language, and the texts that have one
	// by item.
	targets := func() (byLanguage map[string]int, items map[string]bool) {
		blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main"})
		require.NoError(t, err)
		require.Len(t, blocks, 8)
		byLanguage, items = map[string]int{}, map[string]bool{}
		for _, sb := range blocks {
			for _, l := range p.TargetLanguages {
				if sb.Block.HasTarget(l) {
					byLanguage[string(l)]++
					items[sb.ItemName] = true
				}
			}
		}
		return byLanguage, items
	}

	est, err := h.s.convergence.buildConvergenceEstimate(ctx, p, "")
	require.NoError(t, err)
	before, _ := targets()

	h.await(h.start(h.s, p.ID).ID)
	after, items := targets()
	assert.Equal(t, map[string]bool{"app.json": true, "loose.json": true}, items)
	estimated, tokens := map[string]int{}, 0
	for _, l := range est.Locales {
		estimated[l.Locale] = l.ViaAI
		tokens += l.TokenEstimate
	}
	assert.Equal(t, map[string]int{"fr": after["fr"] - before["fr"], "de": after["de"] - before["de"]}, estimated)
	assert.Equal(t, est.Totals.TokenEstimate, tokens)

	// The source counts are those of the same texts: the blank one is held.
	assert.Equal(t, 4, est.Source.Total)
	assert.Equal(t, 3, est.Source.Ready)
	assert.Equal(t, 1, est.Source.Held)
}
