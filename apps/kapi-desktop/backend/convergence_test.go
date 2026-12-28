package backend

import (
	"github.com/neokapi/neokapi/core/credentials/providerenv"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	appconfig "github.com/neokapi/neokapi/host/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newConvergenceProject scaffolds a project whose default flow is an inline
// pseudo-translate flow, with two target locales and a translated:100 ship gate,
// and opens it. Returns the tab and project root.
func newConvergenceProject(t *testing.T, app *App) (*TabInfo, string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "locales"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "locales", "en.json"),
		[]byte(`{"greeting":"Hello","farewell":"Goodbye"}`), 0o644))

	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "Converge",
		Defaults: project.Defaults{
			SourceLanguage:  "en-US",
			TargetLanguages: []model.LocaleID{"fr-FR", "de-DE"},
			Flow:            "pseudo",
		},
		Collections: []project.Collection{{
			Name:    "App",
			Content: []project.ContentItem{{Path: "locales/en.json", Target: "locales/{lang}.json"}},
		}},
		Flows: map[string]*flow.StepsSpec{
			"pseudo": {Steps: []flow.FlowStep{{Tool: "pseudo-translate"}}},
		},
		ShipGate: gate.Gate{"translated": {Pct: 100}},
	}
	path := filepath.Join(root, "project.kapi")
	require.NoError(t, project.Save(path, proj))

	tab, err := app.OpenProject(path)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	return tab, root
}

func TestConcurrentProjectReportsKeepTheirSourceLanguages(t *testing.T) {
	app := newTestApp(t)
	first, _ := newConvergenceProject(t, app)
	second, _ := newConvergenceProject(t, app)
	op := app.getOpenProject(second.ID)
	op.Project.Defaults.SourceLanguage = "it"
	require.NoError(t, app.SaveProject(second.ID))
	owner := app.hostEngine()

	var workers sync.WaitGroup
	for _, tab := range []*TabInfo{first, second} {
		workers.Go(func() {
			_, err := app.GetConvergence(tab.ID)
			assert.NoError(t, err)
		})
		workers.Go(func() {
			_, err := app.GetConvergePlan(tab.ID)
			assert.NoError(t, err)
		})
		workers.Go(func() {
			_, err := app.ReviewQueue(tab.ID, ProjectFilter{})
			assert.NoError(t, err)
		})
	}
	workers.Wait()
	assert.Empty(t, owner.SourceLang)
}

func TestGetConvergence_DerivesCoverage(t *testing.T) {
	app := newTestApp(t)
	tab, root := newConvergenceProject(t, app)

	// Before any translation: both locales present in the report, none translated,
	// neither shippable against translated:100.
	rep, err := app.GetConvergence(tab.ID)
	require.NoError(t, err)
	require.NotNil(t, rep)
	require.Len(t, rep.Locales, 2)
	for _, lc := range rep.Locales {
		assert.Equal(t, 0, lc.Pct["translated"], "%s has no target file yet", lc.Locale)
		assert.False(t, lc.Shippable, "%s gate (translated:100) unmet", lc.Locale)
	}

	// Materialize a fully-translated fr-FR target; coverage reflects it on the
	// next derivation (file-based, the same as `kapi status`).
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "locales", "fr-FR.json"),
		[]byte(`{"greeting":"Bonjour","farewell":"Au revoir"}`), 0o644))

	rep2, err := app.GetConvergence(tab.ID)
	require.NoError(t, err)
	byLoc := map[string]LocalePct{}
	for _, lc := range rep2.Locales {
		byLoc[lc.Locale] = LocalePct{lc.Pct["translated"], lc.Shippable}
	}
	assert.Equal(t, 100, byLoc["fr-FR"].translated, "fr-FR fully translated")
	assert.True(t, byLoc["fr-FR"].shippable, "fr-FR clears translated:100")
	assert.Equal(t, 0, byLoc["de-DE"].translated, "de-DE still untranslated")
	assert.False(t, byLoc["de-DE"].shippable)
}

// LocalePct is a tiny test helper bundling the two fields asserted above.
type LocalePct struct {
	translated int
	shippable  bool
}

func TestBringUpToDate_RunsSharedUpEngine(t *testing.T) {
	app := newTestApp(t)
	tab, root := newConvergenceProject(t, app)

	// BringUpToDate drives the CLI's up engine (loop-to-gate, auto-extract on
	// drift, checks in the loop) and reaches a terminal state.
	require.NoError(t, app.BringUpToDate(tab.ID))
	require.Eventually(t, func() bool {
		s := app.GetRunState()
		return s == string(RunStateComplete) || s == string(RunStateError)
	}, 30*time.Second, 50*time.Millisecond, "the convergence run should reach a terminal state")
	require.Equal(t, string(RunStateComplete), app.GetRunState(), "the pseudo default flow converges")

	// The engine honors the project's target locales (unlike a raw flow run):
	// both target files materialize, so file-derived coverage clears the gate.
	for _, loc := range []string{"fr-FR", "de-DE"} {
		_, serr := os.Stat(filepath.Join(root, "locales", loc+".json"))
		require.NoError(t, serr, "convergence must materialize %s", loc)
	}
	rep, err := app.GetConvergence(tab.ID)
	require.NoError(t, err)
	for _, lc := range rep.Locales {
		assert.Equal(t, 100, lc.Pct["translated"], "%s fully translated", lc.Locale)
		assert.True(t, lc.Shippable, "%s clears translated:100", lc.Locale)
	}

	// The event stream carries the convergence protocol: typed per-pass/locale
	// events and a final structured result (what the runner's run view renders).
	events := app.GetRunEvents()
	var passes int
	var result *host.ConvergeOutput
	for _, ev := range events {
		if ev.Type == "converge_event" {
			require.NotNil(t, ev.ConvergeEvent)
			if ev.ConvergeEvent.Type == convergence.EventPassDone {
				passes++
				assert.Positive(t, ev.ConvergeEvent.Produced)
			}
		}
		if ev.Type == "complete" {
			result = ev.ConvergeResult
		}
	}
	assert.Positive(t, passes, "at least one pass_done event")
	require.NotNil(t, result, "the complete event carries the structured result")
	assert.True(t, result.Converged)
	assert.Empty(t, result.ParkedScopes)
	// Two units in each of two languages, each written once by this run.
	require.NotNil(t, result.Produced, "the desktop's result reports what the run wrote")
	assert.Equal(t, 4, *result.Produced)
}

func TestBringUpToDate_ResolvesRecipeLanguages(t *testing.T) {
	for _, tc := range []struct {
		name    string
		targets []model.LocaleID
	}{
		{name: "source only"},
		{name: "collection targets", targets: []model.LocaleID{"fr-FR"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestApp(t)
			tab, root := newConvergenceProject(t, app)
			op := app.getOpenProject(tab.ID)
			op.Project.Defaults.TargetLanguages = nil
			op.Project.Collections[0].TargetLanguages = tc.targets
			require.NoError(t, app.SaveProject(tab.ID))
			plan, err := app.GetConvergePlan(tab.ID)
			require.NoError(t, err)
			require.Equal(t, len(tc.targets) == 0, plan.Plan.Monolingual)

			require.NoError(t, app.BringUpToDate(tab.ID))
			awaitTerminalRun(t, app)
			require.Equal(t, string(RunStateComplete), app.GetRunState())
			events := app.GetRunEvents()
			require.NotEmpty(t, events)
			event := events[len(events)-1]
			require.Equal(t, "complete", event.Type)
			require.NotNil(t, event.ConvergeResult)
			assert.Equal(t, plan.Plan.Monolingual, event.ConvergeResult.Monolingual)
			assert.Len(t, event.ConvergeResult.Locales, len(tc.targets))
			if plan.Plan.Monolingual {
				assert.Equal(t, "Reconciled the source.", event.Message)
				assert.Positive(t, event.ConvergeResult.ExtractedBlocks)
			}
			for _, target := range tc.targets {
				assert.FileExists(t, filepath.Join(root, "locales", string(target)+".json"))
			}
		})
	}
}

func TestBringUpToDate_RefusesConcurrentRun(t *testing.T) {
	app := newTestApp(t)
	tab, _ := newConvergenceProject(t, app)

	require.NoError(t, app.BringUpToDate(tab.ID))
	// While the first run is live, a second launch is refused.
	err := app.BringUpToDate(tab.ID)
	if err == nil {
		// The first run may already have finished on a fast machine: only a
		// still-running state must refuse.
		t.Skip("first run finished before the second launch; nothing to assert")
	}
	assert.Contains(t, err.Error(), "already running")
	require.Eventually(t, func() bool {
		s := app.GetRunState()
		return s == string(RunStateComplete) || s == string(RunStateError)
	}, 30*time.Second, 50*time.Millisecond)
}

func TestGetConvergePlan_ReportsPendingWorkAndDrift(t *testing.T) {
	app := newTestApp(t)
	tab, _ := newConvergenceProject(t, app)

	// Never extracted, nothing translated: every unit × locale is pending and
	// the store is missing (the drift Bring up to date would heal).
	plan, err := app.GetConvergePlan(tab.ID)
	require.NoError(t, err)
	require.NotNil(t, plan)
	assert.True(t, plan.StoreMissing, "no block store yet")
	assert.Equal(t, 4, plan.Plan.Totals.MissingTarget, "2 units × 2 locales")
	assert.Equal(t, 4, plan.Plan.Totals.AIRemaining, "no content memory → the flow drafts every unit")
	// This project's flow is a single pseudo-translate step: it produces every
	// unit and reaches no provider, so there is no bill to quote. The plan
	// prices the flow it is planning (#1866).
	assert.False(t, plan.Plan.FlowCallsProvider)
	assert.Zero(t, plan.Plan.Totals.TokenEstimate, "a local drafting flow spends nothing")
	assert.NotEmpty(t, plan.Plan.Note, "the token heuristic is disclosed")
	require.Len(t, plan.Plan.Scopes, 2)
	for _, s := range plan.Plan.Scopes {
		assert.Equal(t, 2, s.MissingTarget)
	}
}

func TestGetConvergePlan_AfterARunPricesWhatTheNextPassDrafts(t *testing.T) {
	app := newTestApp(t)
	tab, root := newConvergenceProject(t, app)
	bringUpToDate := func() {
		t.Helper()
		require.NoError(t, app.BringUpToDate(tab.ID))
		require.Eventually(t, func() bool {
			return app.GetRunState() == string(RunStateComplete)
		}, 30*time.Second, 50*time.Millisecond)
	}

	// Bring the project up to date, then re-plan. Every unit has a target now
	// and both languages are shippable, so the next run passes over neither and
	// the pre-flight, which reads the same derivation `kapi up --plan` does,
	// prices nothing, whatever the content memory answers.
	bringUpToDate()
	plan, err := app.GetConvergePlan(tab.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, plan.Plan.Totals.MissingTarget, "every unit holds a target")
	assert.Zero(t, plan.Plan.Totals.Unanswered, "no pass runs, so nothing is drafted")
	assert.Zero(t, plan.Plan.Totals.AIRemaining)
	assert.Empty(t, plan.Plan.Scopes)
	assert.False(t, plan.StoreMissing, "the run's auto-extract populated the store")
	assert.Zero(t, plan.ChangedFiles, "sources unchanged since the run's extract")

	// A new string puts both languages short of their gate, so the next run
	// passes over them: the plan prices the new unit in each. It reads the
	// translations the last run wrote as the next one will, so it knows that the
	// pass reuses those.
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "en.json"),
		[]byte(`{"greeting":"Hello","farewell":"Goodbye","thanks":"Thank you"}`), 0o644))
	plan, err = app.GetConvergePlan(tab.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, plan.Plan.Totals.MissingTarget, "the new unit in both languages")
	assert.Equal(t, 2, plan.Plan.Totals.AIRemaining, "each drafted by the flow")
	assert.Zero(t, plan.Plan.Totals.Unanswered, "the 2 units of each language are reused")
	assert.Zero(t, plan.Plan.Totals.UnreadTargets, "and none is left unpriced")
	assert.Len(t, plan.Plan.Scopes, 2)
}

func TestGetConvergePlan_UnknownTab(t *testing.T) {
	app := newTestApp(t)
	_, err := app.GetConvergePlan("nope")
	require.Error(t, err)
}

// TestBringUpToDate_NoDefaultFlowUsesBuiltinDefault: a recipe with no
// defaults.flow launches fine, the shared up engine synthesizes the built-in
// default flow (#1078 G6: recycle → translate). With the offline demo provider
// the run converges and materializes every target.
func TestBringUpToDate_NoDefaultFlowUsesBuiltinDefault(t *testing.T) {
	app := newTestApp(t)
	app.aiConfig = appconfig.NewAppConfig()
	app.aiConfig.Set(appconfig.KeyAIProvider, "demo")
	tab, root := newCoverageProject(t, app) // no defaults.flow

	require.NoError(t, app.BringUpToDate(tab.ID), "a flowless recipe must launch, not error")
	require.Eventually(t, func() bool {
		s := app.GetRunState()
		return s == string(RunStateComplete) || s == string(RunStateError)
	}, 30*time.Second, 50*time.Millisecond, "the convergence run should reach a terminal state")
	require.Equal(t, string(RunStateComplete), app.GetRunState(), "the built-in default (demo provider) converges")

	for _, loc := range []string{"fr-FR", "de-DE"} {
		_, serr := os.Stat(filepath.Join(root, "locales", loc+".json"))
		require.NoError(t, serr, "the built-in default must materialize %s", loc)
	}

	// The final structured result reports the built-in default flow.
	var result *host.ConvergeOutput
	for _, ev := range app.GetRunEvents() {
		if ev.Type == "complete" {
			result = ev.ConvergeResult
		}
	}
	require.NotNil(t, result)
	assert.Equal(t, host.BuiltinDefaultFlowLabel, result.Flow)
}

// TestGetConvergence_MissingProjectFiles: a tab whose recipe vanished from
// disk (moved/deleted directory) gets the typed friendly error, not a raw
// open-error, and both derivation bindings agree.
func TestGetConvergence_MissingProjectFiles(t *testing.T) {
	app := newTestApp(t)
	tab, root := newConvergenceProject(t, app)
	require.NoError(t, os.Rename(
		filepath.Join(root, "project.kapi"),
		filepath.Join(root, "project.kapi.moved")))

	_, err := app.GetConvergence(tab.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project files are missing or moved")

	_, err = app.GetConvergePlan(tab.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project files are missing or moved")

	// The file returns → derivations recover without reopening the tab.
	require.NoError(t, os.Rename(
		filepath.Join(root, "project.kapi.moved"),
		filepath.Join(root, "project.kapi")))
	_, err = app.GetConvergence(tab.ID)
	require.NoError(t, err)
}

func TestGetConvergence_UnknownTab(t *testing.T) {
	app := newTestApp(t)
	_, err := app.GetConvergence("nope")
	require.Error(t, err)
}

func TestDecideEstablish_PromotesToReviewed(t *testing.T) {
	app := newTestApp(t)
	tab, root := newConvergenceProject(t, app)

	// Materialize a fully-translated fr-FR target so its units enter the review
	// queue (translated, not yet approved).
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "locales", "fr-FR.json"),
		[]byte(`{"greeting":"Bonjour","farewell":"Au revoir"}`), 0o644))

	rep, err := app.GetConvergence(tab.ID)
	require.NoError(t, err)
	var item *struct{ Locale, File, Key string }
	for _, it := range rep.Review {
		if it.Locale == "fr-FR" {
			item = &struct{ Locale, File, Key string }{it.Locale, it.File, it.Key}
			break
		}
	}
	require.NotNil(t, item, "fr-FR has translated units awaiting review")

	read := blockVia(t, app, tab.ID, filepath.ToSlash(item.File), item.Key)
	res := applyVia(t, app, tab.ID, change.Set{Ops: []change.Op{decideOp(read.Ref, read.Rev, change.OutcomeEstablish)}})
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	after, err := app.GetConvergence(tab.ID)
	require.NoError(t, err)
	for _, lc := range after.Locales {
		if lc.Locale == "fr-FR" {
			assert.Equal(t, 50, lc.Pct["established"], "1 of 2 fr-FR units approved")
		}
	}
	// The approved unit left the queue.
	for _, it := range after.Review {
		if it.Locale == "fr-FR" {
			assert.NotEqual(t, item.Key, it.Key, "the approved unit is gone")
		}
	}
}

// A convergence run started with an explicit provider runs with it: demo over
// a preset that names a provider with no key converges, and the same run
// without it fails on the missing key.
func TestBringUpToDateWith_ExplicitProvider(t *testing.T) {
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	for _, names := range providerenv.Vars {
		for _, n := range names {
			t.Setenv(n, "")
		}
	}
	t.Setenv("KAPI_AI_PROVIDER", "")
	t.Setenv("KAPI_AI_MODEL", "")
	app := newTestApp(t)
	tab, root := newConvergenceProject(t, app)
	op := app.getOpenProject(tab.ID)
	op.Project.Defaults.Flow = ""
	op.Project.Defaults.Tools = map[string]map[string]any{"translate": {"provider": "anthropic"}}
	require.NoError(t, project.Save(op.Path, op.Project))

	finish := func() string {
		require.Eventually(t, func() bool {
			s := app.GetRunState()
			return s == string(RunStateComplete) || s == string(RunStateError)
		}, 60*time.Second, 50*time.Millisecond)
		return app.GetRunState()
	}
	require.NoError(t, app.BringUpToDate(tab.ID))
	require.Equal(t, string(RunStateError), finish(), "anthropic has no key")

	require.NoError(t, app.BringUpToDateWith(tab.ID, RunAIOptions{Provider: "demo"}))
	require.Equal(t, string(RunStateComplete), finish())
	_, err := os.Stat(filepath.Join(root, "locales", "fr-FR.json"))
	require.NoError(t, err, "the demo provider translated fr-FR")
}
