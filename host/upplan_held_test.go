package host

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/tool"
)

// heldProject is parkedReviewProject with Norwegian only, a flow that recycles
// before it drafts, and the given ship gate. nb is the Norwegian file it starts
// with, or "" for none.
func heldProject(t *testing.T, ship gate.Gate, nb string) (a *App, recipe, dir string) {
	t.Helper()
	a, _, recipe, dir = parkedReviewProject(t)
	t.Cleanup(a.Shutdown)
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.TargetLanguages = []model.LocaleID{"nb"}
	proj.ShipGate = ship
	proj.Flows["translate"].Steps = []flow.FlowStep{
		{Tool: "recycle", Config: map[string]any{"fill_target": true}},
		{Tool: "translate", Config: map[string]any{"provider": "demo", "skip_matched": true}},
	}
	require.NoError(t, project.Save(recipe, proj))
	if nb != "" {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "site", "locales"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "site", "locales", "nb.json"), []byte(nb), 0o644))
	}
	return a, recipe, dir
}

func upPlan(t *testing.T, a *App, recipe string) UpPlanOutput {
	t.Helper()
	plan, err := a.UpPlan(t.Context(), recipe, "en")
	require.NoError(t, err)
	totals := plan.Totals
	assert.Equal(t, totals.MissingTarget+totals.Stale+totals.Unanswered,
		totals.MemoryExact+totals.Drafts+totals.AIRemaining+totals.OutOfReach+totals.Held, "each planned unit is counted once")
	assert.Equal(t, totals.MissingTarget+totals.Stale+totals.Unanswered-totals.Held, totals.ToTranslate)
	return *plan
}

func up(t *testing.T, a *App, recipe string) (out *ConvergeOutput, viaAI int) {
	t.Helper()
	out, err := a.RunUp(t.Context(), recipe, "en", UpOptions{UntilGate: true, NoChecks: true, OnEvent: func(ev convergence.Event) {
		if ev.Type == convergence.EventLocaleDone && ev.Pass == 1 {
			viaAI += ev.ViaAI
		}
	}})
	require.NoError(t, err)
	return out, viaAI
}

func planText(t *testing.T, plan UpPlanOutput) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, plan.FormatText(&buf))
	return buf.String()
}

const twoNorwegianTexts = `{"title": "Tidevannsvindu", "subtitle": "Når prognosen tillater dette"}`

// A run that translated the missing texts of a language that waits for a person
// leaves nothing to translate: the translations are held, and the next plan and
// the first line of the next run count them that way. The language file exists
// and lacks them, and the review list has them.
func TestUpPlan_HeldTranslationsOfAFileAreNotWork(t *testing.T) {
	a, recipe, _ := heldProject(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}, twoNorwegianTexts)

	before := upPlan(t, a, recipe)
	assert.Equal(t, 2, before.Totals.ToTranslate)
	assert.Equal(t, 2, before.Totals.AIRemaining)
	assert.Zero(t, before.Totals.Held)

	out, viaAI := up(t, a, recipe)
	assert.Equal(t, 2, viaAI, "the plan and the run count the same")
	require.NotNil(t, out.Produced)
	assert.Zero(t, *out.Produced)

	after := upPlan(t, a, recipe)
	assert.Zero(t, after.Totals.ToTranslate)
	assert.Equal(t, 2, after.Totals.Held)
	assert.Zero(t, after.Totals.Drafts)
	assert.Equal(t, "plan: nothing to translate · 2 translation(s) ready, not written: nb waits for a person", formatPlanLine(after))
	text := planText(t, after)
	assert.Contains(t, text, "`kapi status --review` lists them")
	assert.NotContains(t, text, "so the pass drafts them")
	var waits []string
	for _, waiting := range waitingTexts(t, a, recipe) {
		waits = append(waits, waiting.Key)
	}
	assert.Subset(t, waits, []string{"cta", "footer"})

	_, viaAI = up(t, a, recipe)
	assert.Zero(t, viaAI)
}

// A run without materialize: on-converge writes its drafts to the language file.
// They wait for the review the gate requires, and the next run writes the same
// ones, so the plan has nothing to translate. A new source and a changed one are
// still work, and the drafts in another file are not.
func TestUpPlan_DraftsInTheFileAreNotWork(t *testing.T) {
	a, recipe, dir := heldProject(t, gate.Gate{"established": {Pct: 100}}, "")
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.Materialize = ""
	proj.Collections = append(proj.Collections, project.Collection{Name: "help", Path: "src/help.json", Target: "site/help/{lang}.json"})
	require.NoError(t, project.Save(recipe, proj))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "help.json"),
		[]byte(`{"open": "Open the gate", "close": "Close the gate"}`), 0o644))

	out, viaAI := up(t, a, recipe)
	require.Positive(t, viaAI)
	require.NotNil(t, out.Produced)
	assert.Equal(t, viaAI, *out.Produced)

	for range 2 {
		after := upPlan(t, a, recipe)
		assert.Zero(t, after.Totals.ToTranslate)
		assert.Zero(t, after.Totals.Unanswered)
		assert.Zero(t, after.Totals.Held, "the file has them")
		assert.Equal(t, viaAI, after.Totals.InFiles)
		assert.Empty(t, after.Scopes)
		assert.Equal(t, fmt.Sprintf("plan: nothing to translate · %d translation(s) in the language files: nb waits for a person", viaAI),
			formatPlanLine(after))
		assert.Contains(t, planText(t, after), fmt.Sprintf("Nothing to translate: %d translation(s) are in the language files, and nb waits for a person.", viaAI))

		again, viaAI := up(t, a, recipe)
		assert.Zero(t, viaAI)
		assert.Zero(t, *again.Produced)
	}
	assert.Len(t, waitingTexts(t, a, recipe), viaAI, "the review list has them")

	source := filepath.Join(dir, "src", "en.json")
	raw, err := os.ReadFile(source)
	require.NoError(t, err)
	var texts map[string]string
	require.NoError(t, json.Unmarshal(raw, &texts))
	texts["title"], texts["added"] = "Another title", "A new line"
	raw, err = json.Marshal(texts)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(source, raw, 0o644))

	next := upPlan(t, a, recipe)
	assert.Equal(t, 1, next.Totals.MissingTarget)
	assert.Equal(t, 1, next.Totals.Stale)
	assert.Equal(t, 2, next.Totals.ToTranslate)
	assert.Equal(t, 2, next.Totals.AIRemaining)
	assert.Equal(t, 2, next.Totals.InFiles, "the drafts of help.json")
	assert.Contains(t, planText(t, next), "2 other translation(s) are in the language files already.")
}

// The drafts of a file that were made with an older prompt can still be
// translated again. Then they are work.
func TestPlanUnder_TranslatesDraftsOfTheFilesAgain(t *testing.T) {
	plan := UpPlanOutput{FlowCallsProvider: true, FlowDrafts: true, inFilesOf: []string{"nb"}, Totals: UpPlanScope{
		InFiles: 5, inFilesOlder: 3, OlderPrompt: 3, OlderPromptTokens: 1200,
	}}
	kept := planUnder(plan, tool.OlderPromptKeep)
	assert.Equal(t, plan.Totals, kept.Totals)
	assert.Equal(t, "plan: nothing to translate · 5 translation(s) in the language files: nb waits for a person"+
		" · 3 AI translation(s) made with an older prompt, kept (≈1.2k tokens to translate again with --redraft=redraft)", formatPlanLine(kept))
	assert.Contains(t, planText(t, kept), "Translating them again costs ≈1.2k tokens")

	again := planUnder(plan, tool.OlderPromptRedraft)
	assert.Equal(t, 2, again.Totals.InFiles)
	assert.Equal(t, 3, again.Totals.ToTranslate)
	assert.Equal(t, 3, again.Totals.AIRemaining)
	assert.Zero(t, again.Totals.Drafts)
	assert.Contains(t, formatPlanLine(again), "drafting 3 block(s)")
}

// Before the first run of a language without a file, every text is work: the
// run stores the translations where the review list reads them. After it, they
// are held and listed.
func TestUpPlan_HeldDraftsWithoutAFileAreListed(t *testing.T) {
	a, recipe, _ := heldProject(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 50}}, "")
	seedMemory(t, a, recipe, map[string]string{"Tide window": "Tidevannsvindu"})

	before := upPlan(t, a, recipe)
	assert.Equal(t, 4, before.Totals.ToTranslate)
	assert.Equal(t, 1, before.Totals.MemoryExact)
	assert.Equal(t, 3, before.Totals.AIRemaining)

	_, viaAI := up(t, a, recipe)
	assert.Equal(t, 3, viaAI)

	after := upPlan(t, a, recipe)
	assert.Zero(t, after.Totals.ToTranslate)
	assert.Equal(t, 3, after.Totals.Held)
	assert.Len(t, waitingTexts(t, a, recipe), 4)
	assert.Contains(t, planText(t, after), "`kapi status --review` lists them.")
}

// Once the approvals meet the gate, the held translations are work again: the
// next run writes them.
func TestUpPlan_HeldTranslationsAreWorkOnceTheGateIsMet(t *testing.T) {
	a, recipe, dir := heldProject(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 50}}, twoNorwegianTexts)
	up(t, a, recipe)
	require.Equal(t, 2, upPlan(t, a, recipe).Totals.Held)

	approveWaiting(t, a, recipe)
	plan := upPlan(t, a, recipe)
	assert.Zero(t, plan.Totals.Held)
	assert.Equal(t, 2, plan.Totals.ToTranslate)
	assert.Equal(t, 2, plan.Totals.Drafts)

	out, viaAI := up(t, a, recipe)
	assert.Zero(t, viaAI)
	require.NotNil(t, out.Produced)
	assert.Equal(t, 2, *out.Produced)
	require.Len(t, out.Locales, 1)
	assert.Equal(t, 2, out.Locales[0].Produced)
	written, err := os.ReadFile(filepath.Join(dir, "site", "locales", "nb.json"))
	require.NoError(t, err)
	assert.Contains(t, string(written), `"cta"`)
	assert.Zero(t, upPlan(t, a, recipe).Totals.ToTranslate)
}

// A gate that asks for translations only is one a run can meet, so a missing
// text is work however far the language is from it.
func TestUpPlan_ALanguageARunCanFinishIsNotHeld(t *testing.T) {
	a, recipe, _ := heldProject(t, gate.Gate{"translated": {Pct: 100}}, twoNorwegianTexts)
	seedMemory(t, a, recipe, map[string]string{"Plan a crossing": "Planlegg en overfart"})
	plan := upPlan(t, a, recipe)
	assert.Zero(t, plan.Totals.Held)
	assert.Equal(t, 1, plan.Totals.MemoryExact)
	assert.Equal(t, 1, plan.Totals.AIRemaining)
	assert.Equal(t, 2, plan.Totals.ToTranslate)
}

// The plan asks for a stored translation as the run does, with the text's
// earlier version, so it counts a call to the AI model for each text that the
// run sends to it.
func TestUpPlan_CountsTheCallsForAChangedText(t *testing.T) {
	a, recipe, dir := heldProject(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}, "")
	up(t, a, recipe)
	approveWaiting(t, a, recipe)
	out, _ := up(t, a, recipe)
	require.NotNil(t, out.Produced)
	require.Equal(t, 4, *out.Produced)

	source := bytes.Replace([]byte(parkedReviewSource), []byte("Plan a crossing"), []byte("Plan your crossing"), 1)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "en.json"), source, 0o644))
	for run := range 3 {
		plan := upPlan(t, a, recipe)
		_, viaAI := up(t, a, recipe)
		assert.Equal(t, viaAI, plan.Totals.AIRemaining, "run %d", run+1)
	}
}

// A recycle-only pass counts the translations it adds. One that a gate withholds
// is kept for review, whether or not the language has a file, so it is counted
// once. A second pass adds none.
func TestRecycleExactMatches_CountsOnlyNewTranslations(t *testing.T) {
	ship := gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}
	for _, tc := range []struct {
		name, nb string
	}{
		{"a language without a file", ""},
		{"a file the gate withholds", twoNorwegianTexts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, recipe, dir := heldProject(t, ship, tc.nb)
			seedMemory(t, a, recipe, map[string]string{"Plan a crossing": "Planlegg en overfart"})
			first, err := a.RecycleExactMatches(t.Context(), recipe, "en", RecycleOptions{})
			require.NoError(t, err)
			assert.Equal(t, 1, first.Blocks)
			assert.Equal(t, map[string]string{"cta": "Planlegg en overfart"}, keptTexts(t, a, dir, "nb"))
			again, err := a.RecycleExactMatches(t.Context(), recipe, "en", RecycleOptions{})
			require.NoError(t, err)
			assert.Zero(t, again.Blocks)
			assert.Empty(t, again.ByLocale)
		})
	}
}

// Drafts in the language files, and translations that somebody wrote, both wait
// for a person. A plan without work states each of them.
func TestUpPlanText_DraftsInTheFilesBesideCorrectedTranslations(t *testing.T) {
	plan := UpPlanOutput{Totals: UpPlanScope{InFiles: 4, LeftForPerson: 1}, inFilesOf: []string{"de", "fr"}, waiting: 2}
	assert.Equal(t, "plan: nothing to translate · 4 translation(s) in the language files: de, fr wait for a person"+
		" · 2 have a new translation since their source changed, and wait for a person"+
		" · 1 wait for a person: their source changed after somebody wrote the translation", formatPlanLine(plan))
	var text strings.Builder
	require.NoError(t, plan.FormatText(&text))
	assert.Contains(t, text.String(), "Nothing to translate: 4 translation(s) are in the language files, and de, fr wait for a person.")
	assert.Contains(t, text.String(), "\n  1 block(s) wait for a person: ")
	assert.Contains(t, text.String(), "\n  2 block(s) have a new translation since their source changed")
}

// Translating the held translations of an older prompt again is work.
func TestPlanUnder_TranslatesHeldTranslationsAgain(t *testing.T) {
	s := UpPlanScope{Locale: "nb", MissingTarget: 3, Drafts: 3, OlderPrompt: 2, OlderPromptTokens: 40,
		storedReady: unitKinds{missing: 3}, olderReady: unitKinds{missing: 2}}
	s.hold()
	s.ToTranslate = s.work().total()
	require.Equal(t, 3, s.Held)
	require.Zero(t, s.ToTranslate)

	plan := planUnder(UpPlanOutput{Totals: s, Scopes: []UpPlanScope{s}, FlowCallsProvider: true}, tool.OlderPromptRedraft)
	assert.Equal(t, 1, plan.Totals.Held)
	assert.Equal(t, 2, plan.Totals.ToTranslate)
	assert.Equal(t, 2, plan.Totals.AIRemaining)
	assert.Zero(t, plan.Totals.Drafts)
	assert.Equal(t, 40, plan.Totals.TokenEstimate)
	assert.Contains(t, formatPlanLine(plan), "2 block(s) missing")
}

// The original of an approved translation changes, and a run drafts it again. The
// new draft waits for a person, in the workspace home or in the language file, so
// the runs after that one have nothing to translate.
func TestUpPlan_ANewDraftOfAChangedOriginalIsNotWork(t *testing.T) {
	for _, tc := range []struct {
		name, materialize, line string
		count                   func(UpPlanScope) int
	}{
		{"kept in the workspace", project.MaterializeOnConverge,
			"plan: nothing to translate · 1 translation(s) ready, not written: nb waits for a person", func(s UpPlanScope) int { return s.Held }},
		{"written to the file", "",
			"plan: nothing to translate · 1 translation(s) in the language files: nb waits for a person", func(s UpPlanScope) int { return s.InFiles }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, recipe, dir := heldProject(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}, "")
			proj, err := project.Load(recipe)
			require.NoError(t, err)
			proj.Defaults.Materialize = tc.materialize
			require.NoError(t, project.Save(recipe, proj))
			up(t, a, recipe)
			approveWaiting(t, a, recipe)
			up(t, a, recipe)
			editOriginal(t, dir, "Plan a crossing", "Plan your crossing")

			plan := upPlan(t, a, recipe)
			assert.Equal(t, 1, plan.Totals.ToTranslate)
			assert.Equal(t, 1, plan.Totals.Stale)
			_, viaAI := up(t, a, recipe)
			assert.Equal(t, 1, viaAI)
			for run := range 2 {
				plan := upPlan(t, a, recipe)
				assert.Zero(t, plan.Totals.ToTranslate, "run %d", run+2)
				assert.Equal(t, 1, tc.count(plan.Totals))
				assert.Equal(t, tc.line, formatPlanLine(plan))
				_, viaAI := up(t, a, recipe)
				assert.Zero(t, viaAI)
			}
			assert.Len(t, waitingTexts(t, a, recipe), 1, "the review list has it")
		})
	}
}

// After a rejection the plan counts one call to the AI model for the run that makes
// the new draft, and none for the runs after it, as the runs do.
func TestUpPlan_CountsTheCallsAfterARejection(t *testing.T) {
	a, recipe, _ := heldProject(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}, "")
	up(t, a, recipe)
	rejected := false
	for _, it := range waitingTexts(t, a, recipe) {
		if it.Key == "cta" {
			var err error
			rejected, err = decideUnit(t.Context(), a, recipe, ReviewUnitRef{File: it.File, Locale: it.Locale, Key: it.Key}, ReviewDecisionRejected, "Too long.")
			require.NoError(t, err)
		}
	}
	require.True(t, rejected)
	for run, calls := range []int{1, 0, 0} {
		plan := upPlan(t, a, recipe)
		assert.Equal(t, calls, plan.Totals.AIRemaining, "the plan of run %d", run+1)
		assert.Equal(t, calls, plan.Totals.ToTranslate, "the plan of run %d", run+1)
		assert.Equal(t, 4-calls, plan.Totals.Held, "the plan of run %d", run+1)
		_, viaAI := up(t, a, recipe)
		assert.Equal(t, calls, viaAI, "run %d", run+1)
	}
}

// In a string catalog the original and the translations are in one file. Each run
// counts the same texts as waiting for review as the review list has.
func TestUp_CountsWhatWaitsInAStringCatalog(t *testing.T) {
	a, recipe, dir := heldProject(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}, "")
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Collections = []project.Collection{{Name: "app", Path: "src/App.xcstrings", Target: "src/App.xcstrings"}}
	require.NoError(t, project.Save(recipe, proj))
	unit := func(text string) string { return `{"stringUnit":{"state":"translated","value":"` + text + `"}}` }
	catalog := filepath.Join(dir, "src", "App.xcstrings")
	require.NoError(t, os.WriteFile(catalog, []byte(`{"sourceLanguage":"en","version":"1.0","strings":{
  "fleet":{"localizations":{"en":`+unit("Fleet")+`,"nb":`+unit("Flåte")+`}},
  "port":{"localizations":{"en":`+unit("Port")+`}},
  "save":{"localizations":{"en":`+unit("Save")+`}}}}`), 0o644))
	up(t, a, recipe)
	approveWaiting(t, a, recipe)
	up(t, a, recipe)

	// Somebody wrote the translation of the first text, and a run made the one of
	// the second.
	for _, edit := range [][2]string{{"Fleet", "Our fleet"}, {"Port", "Our port"}} {
		data, err := os.ReadFile(catalog)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(catalog, bytes.Replace(data, []byte(`"`+edit[0]+`"`), []byte(`"`+edit[1]+`"`), 1), 0o644))
	}
	for run := range 3 {
		out, _ := up(t, a, recipe)
		assert.Len(t, waitingTexts(t, a, recipe), 2)
		assert.Equal(t, 2, out.WaitingForReview, "run %d", run+1)
	}
}
