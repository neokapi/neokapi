package server

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/ai/tools/toolstest"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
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

	// A client offers to buy credits only where the owner can do that.
	assert.False(t, view.Credits.Purchasable, "this server takes no payment")
	s.PlatformConfig = openedPayment()
	account := stripetest.New()
	t.Cleanup(account.Close)
	addPrices(account)
	s.StripeClient = billing.NewStripeClient("sk_test_1", billing.WithStripeAPI(account.URL))
	view, err = s.convergence.buildConvergenceEstimate(t.Context(), proj, "")
	require.NoError(t, err)
	assert.True(t, view.Credits.Purchasable)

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
	require.NoError(t, h.cs.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "blank.json", Format: "json", CollectionID: "notes"}))
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p.ID, "main", "blank.json", []*model.Block{text("blank.0", " ")}))
	require.NoError(t, h.cs.StoreBlocks(ctx, p.ID, "main", []*model.Block{text("adrift", "A text in no item")}))
	// targets counts the translations by language, and the texts that have one
	// by item.
	targets := func() (byLanguage map[string]int, items map[string]bool) {
		blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main"})
		require.NoError(t, err)
		require.Len(t, blocks, 9)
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

	run := h.await(h.start(h.s, p.ID).ID)
	assert.Equal(t, est.Source.Held, run.BlockedOnSource, "the run holds what the estimate said")
	assert.Empty(t, h.held(p.ID, convergence.StallSourceNotReady), "a document with a ready text is not held, and neither is a source-only one")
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

// TestConvergenceEstimate_ShowsCreditsWhereARunSpendsThem compares the estimate
// with the credit ledger after the run, for a language and the pseudo language,
// on every kind of provider a workspace drafts with. A workspace on a provider
// of its own drafts with a balance below zero and enters nothing in the ledger.
func TestConvergenceEstimate_ShowsCreditsWhereARunSpendsThem(t *testing.T) {
	const ws = "ws-spend"
	own := func(provider aiprovider.ProviderID, url string) *bstore.ProviderConfig {
		return &bstore.ProviderConfig{ID: "own", WorkspaceID: ws, Type: string(provider), BaseURL: url}
	}
	for name, tc := range map[string]struct {
		own      *bstore.ProviderConfig
		used     int64 // credits used before the run, of the 1,000,000 granted
		platform bool  // the run is on the AI of the platform
		held     bool  // the run stops for credits
	}{
		"the AI of the platform":                  {platform: true},
		"the AI of the platform, no credits left": {used: 1_050_000, platform: true, held: true},
		"an AI key of its own":                    {own: own(outageFakeProvider, "")},
		"an AI key of its own, no credits left":   {own: own(outageFakeProvider, ""), used: 1_050_000},
		"its own simulated AI, no credits left":   {own: own(aiprovider.PseudoAI, "latency=none"), used: 1_050_000},
	} {
		t.Run(name, func(t *testing.T) {
			h := newOutageHarnessWith(t, func(d *jobs.WorkerDeps) { d.PseudoAI = jobs.ParsePseudoAIAccess(ws) })
			ctx := t.Context()
			h.saved.Store(tc.own)
			credits, err := billing.NewPgBillingStore(pgtest.NewTestDB(t))
			require.NoError(t, err)
			require.NoError(t, credits.GrantCredits(ctx, ws, 1_000_000, billing.SourcePurchased))
			require.NoError(t, credits.DeductCredits(ctx, ws, tc.used, "ai_translation", "an earlier run"))
			h.s.BillingStore, h.workerBilling.Store = credits, credits
			balance, err := credits.CheckCredits(ctx, ws)
			require.NoError(t, err)
			require.Equal(t, 1_000_000-tc.used, balance)

			proj, err := h.cs.GetProject(ctx, h.projectIn("spend", ws))
			require.NoError(t, err)
			proj.TargetLanguages = []model.LocaleID{"fr", "qpa"}
			require.NoError(t, h.cs.UpdateProject(ctx, proj))

			est, err := h.s.convergence.buildConvergenceEstimate(ctx, proj, "")
			require.NoError(t, err)
			run := h.await(h.start(h.s, proj.ID).ID)

			// The credits the run entered in the ledger, by language.
			spent := map[string]int64{}
			entries, err := credits.GetLedger(ctx, ws, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
			require.NoError(t, err)
			for _, e := range entries {
				if e.Amount >= 0 || e.ReferenceID == "an earlier run" {
					continue
				}
				id, _, _ := strings.Cut(e.ReferenceID, ":")
				job, err := h.jobs.GetJob(ctx, id)
				require.NoError(t, err)
				spent[job.TargetLocale] -= e.Amount
				assert.Equal(t, billing.TokensToCredits(job.TokensUsed), -e.Amount, "the job has the tokens it was billed for")
			}

			drafted := 6
			if tc.held {
				drafted = 0
				assert.Equal(t, StallNeedsCredits, run.StallReason)
			} else {
				require.Equal(t, bstore.ConvergenceRunConverged, run.State)
				used := h.activity(proj.ID).Tokens
				assert.Positive(t, used, "the activity of the run has the tokens of its jobs")
				if tc.platform {
					assert.Equal(t, spent["fr"]+spent["qpa"], billing.TokensToCredits(used))
				}
			}
			require.Len(t, est.Locales, 2)
			for _, l := range est.Locales {
				assert.Equal(t, 6, l.Pending, l.Locale)
				assert.Equal(t, 6, l.ViaAI, l.Locale)
				assert.Positive(t, l.TokenEstimate, l.Locale)
				assert.Equal(t, drafted, h.targetsIn(proj.ID, model.LocaleID(l.Locale)), l.Locale)
				assert.Equal(t, tc.platform && !tc.held, spent[l.Locale] > 0, l.Locale)
			}
			assert.Equal(t, 12, est.Totals.ViaAI)
			assert.Equal(t, !tc.platform, est.OwnAI)
			if !tc.platform {
				assert.Nil(t, est.Credits)
				return
			}
			require.NotNil(t, est.Credits)
			assert.Equal(t, balance, est.Credits.Balance)
			assert.Positive(t, est.Credits.EstimatedCredits)
			assert.Equal(t, !tc.held, est.Credits.CoversAllAI)
			assert.Zero(t, est.Credits.CoversAIUnits)
		})
	}
}

// billedProvider is a provider that reports the tokens of a real one for each
// request (toolstest.BilledProvider).
const billedProvider aiprovider.ProviderID = "billed-fake"

var registerBilledOnce sync.Once

// TestConvergenceEstimate_IsWhatTheRunSpends compares the estimated credits with
// the credit ledger after the run, for a document of several jobs in a
// collection with a voice and small files in one without, and for small files
// alone. Those share requests, more of them than the estimate counts with
// (tools.RequestTokens.Together).
func TestConvergenceEstimate_IsWhatTheRunSpends(t *testing.T) {
	document, ui := toolstest.Translations()
	t.Run("a document and small files", func(t *testing.T) {
		estimateIsWhatTheRunSpends(t, 1.25, func(store func(collection, item string, texts []toolstest.Translation)) {
			store("docs", "guide.md", document)
			store("app", "app.json", ui[:30])
			for i := 30; i < 60; i += 5 {
				store("app", fmt.Sprintf("app-%d.json", i), ui[i:i+5])
			}
		})
	})
	t.Run("small files", func(t *testing.T) {
		estimateIsWhatTheRunSpends(t, 1.75, func(store func(collection, item string, texts []toolstest.Translation)) {
			for i := range 40 {
				first := i * 2 % 70
				store("docs", fmt.Sprintf("page-%02d.md", i), ui[first:first+5])
			}
		})
	})
}

// estimateIsWhatTheRunSpends fails when the estimate is lower than the bill, or
// higher than most times the bill. The allowance below is that of the count of
// tokens.
func estimateIsWhatTheRunSpends(t *testing.T, most float64, files func(store func(collection, item string, texts []toolstest.Translation))) {
	t.Helper()
	registerBilledOnce.Do(func() {
		aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: billedProvider, Label: "Billed fake", Keyless: true},
			func(aiprovider.Config) aiprovider.LLMProvider { return toolstest.NewBilledProvider() })
	})
	const ws = "ws-billed"
	h := newOutageHarnessWith(t, func(d *jobs.WorkerDeps) {
		d.Platform = &jobs.PlatformProviderConfig{Provider: string(billedProvider)}
	})
	ctx := t.Context()
	credits, err := billing.NewPgBillingStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	require.NoError(t, credits.GrantCredits(ctx, ws, 1_000_000, billing.SourcePurchased))
	h.s.BillingStore, h.workerBilling.Store = credits, credits

	p, err := h.cs.GetProject(ctx, h.projectIn("billed", ws))
	require.NoError(t, err)
	for _, item := range []string{"a.json", "b.json"} {
		require.NoError(t, h.cs.DeleteItem(ctx, p.ID, "main", item))
	}
	p.TargetLanguages = []model.LocaleID{"nb"}
	// Some of the sentences break a rule of the voice.
	p.Properties = map[string]string{platstore.TranslateAfterProperty: string(model.TranslateAfterNone)}
	require.NoError(t, h.cs.UpdateProject(ctx, p))

	raw, err := os.ReadFile("../../core/profile/testdata/repovoice/documentation.voice.yaml")
	require.NoError(t, err)
	var voice coreprofile.VoiceProfile
	require.NoError(t, yaml.Unmarshal(raw, &voice))
	voice.Scope = ws
	require.NoError(t, h.voice.CreateProfile(ctx, &voice))
	for name, config := range map[string]map[string]string{"docs": {coreprofile.PropertyProfileID: voice.ID}, "app": nil} {
		require.NoError(t, h.cs.CreateCollection(ctx, &platstore.Collection{ID: name, ProjectID: p.ID, Name: name, Kind: platstore.CollectionUploaded, ConnectorConfig: config}))
	}
	total := 0
	files(func(collection, item string, texts []toolstest.Translation) {
		total += len(texts)
		blocks := make([]*model.Block, len(texts))
		for i, text := range texts {
			blocks[i] = model.NewBlock(fmt.Sprintf("%s.%d", item, i), text.Source)
		}
		require.NoError(t, h.cs.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: item, Format: "json", CollectionID: collection}))
		require.NoError(t, h.cs.StoreBlocksForItem(ctx, p.ID, "main", item, blocks))
	})

	est, err := h.s.convergence.buildConvergenceEstimate(ctx, p, "")
	require.NoError(t, err)
	require.Equal(t, total, est.Totals.ViaAI)
	h.await(h.start(h.s, p.ID).ID)
	require.Equal(t, total, h.targetsIn(p.ID, "nb"), "the run drafts every text")

	var spent int64
	entries, err := credits.GetLedger(ctx, ws, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	require.NoError(t, err)
	for _, e := range entries {
		spent -= min(e.Amount, 0)
	}
	require.Positive(t, spent)
	t.Logf("estimated %d credits, spent %d", est.Credits.EstimatedCredits, spent)
	ratio := float64(est.Credits.EstimatedCredits) / float64(spent)
	assert.Greater(t, ratio, 0.95)
	assert.Less(t, ratio, most)
}

// A stream that drafts nothing takes what content memory holds. Its run spends
// no credits.
func TestConvergenceEstimate_NoCreditsForAStreamThatDraftsNothing(t *testing.T) {
	h := newOutageHarness(t)
	ctx := t.Context()
	h.s.BillingStore = balanceBillingStore{mockBillingStore: &mockBillingStore{}, balance: 1000}
	p := h.projectIn("preview", "ws-preview")
	h.overlayWith(p, "pr/1", "c.json")
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	est, err := h.s.convergence.buildConvergenceEstimate(ctx, proj, "pr/1")
	require.NoError(t, err)
	assert.Positive(t, est.Totals.Pending)
	assert.Zero(t, est.Totals.ViaAI)
	assert.Zero(t, est.Totals.TokenEstimate)
	assert.Nil(t, est.Credits)

	h.saved.Store(&bstore.ProviderConfig{ID: "own", WorkspaceID: "ws-preview", Type: string(outageFakeProvider)})
	onMain, err := h.s.convergence.buildConvergenceEstimate(ctx, proj, "")
	require.NoError(t, err)
	assert.True(t, onMain.OwnAI)
	est, err = h.s.convergence.buildConvergenceEstimate(ctx, proj, "pr/1")
	require.NoError(t, err)
	assert.False(t, est.OwnAI)
}

// A run drafts no item that needs a person in the language. The estimate leaves
// its texts out of the work and counts them apart.
func TestConvergenceEstimate_LeavesOutWhatNeedsAPerson(t *testing.T) {
	h := newOutageHarness(t)
	ctx := t.Context()
	proj, err := h.cs.GetProject(ctx, needsPersonProject(t, h, "left-to-a-person"))
	require.NoError(t, err)
	proj.TargetLanguages = append(proj.TargetLanguages, "de")
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	est, err := h.s.convergence.buildConvergenceEstimate(ctx, proj, "")
	require.NoError(t, err)
	require.Len(t, est.Locales, 1, "French has only the item that needs a person")
	assert.Equal(t, "de", est.Locales[0].Locale)
	assert.Equal(t, 6, est.Locales[0].Pending)
	assert.Equal(t, 6, est.Totals.Pending)
	assert.Equal(t, 6-h.targetsIn(proj.ID, "fr"), est.Totals.NeedsPerson, "the French texts without a translation")
	assert.Equal(t, 3, est.Totals.NeedsPerson)
}
