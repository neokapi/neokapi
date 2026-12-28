package host

import (
	"bytes"
	"os"
	"path/filepath"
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
// the first line of the next run count them that way. The language file exists,
// so the review list does not have them, and the plan states that.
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
	assert.Equal(t, 2, after.Totals.HeldUnlisted)
	assert.Zero(t, after.Totals.Drafts)
	assert.Equal(t, "plan: nothing to translate · 2 translation(s) ready, not written: nb waits for a person", formatPlanLine(after))
	text := planText(t, after)
	assert.Contains(t, text, "does not list 2 of them")
	assert.NotContains(t, text, "so the pass drafts them")
	for _, waiting := range waitingTexts(t, a, recipe) {
		assert.Contains(t, []string{"title", "subtitle"}, waiting.Key)
	}

	_, viaAI = up(t, a, recipe)
	assert.Zero(t, viaAI)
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
	assert.Zero(t, after.Totals.HeldUnlisted)
	assert.Len(t, waitingTexts(t, a, recipe), 4)
	assert.Contains(t, planText(t, after), "`kapi status --review` lists 3 of them.")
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

// A recycle-only pass counts the translations it adds. One that a gate holds
// back from an existing file is not added, and neither is one that is there.
func TestRecycleExactMatches_CountsOnlyNewTranslations(t *testing.T) {
	ship := gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}
	for _, tc := range []struct {
		name, nb string
		want     int
	}{
		{"a language without a file", "", 1},
		{"a file the gate withholds", twoNorwegianTexts, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, recipe, _ := heldProject(t, ship, tc.nb)
			seedMemory(t, a, recipe, map[string]string{"Plan a crossing": "Planlegg en overfart"})
			first, err := a.RecycleExactMatches(t.Context(), recipe, "en", RecycleOptions{})
			require.NoError(t, err)
			assert.Equal(t, tc.want, first.Blocks)
			again, err := a.RecycleExactMatches(t.Context(), recipe, "en", RecycleOptions{})
			require.NoError(t, err)
			assert.Zero(t, again.Blocks)
			assert.Empty(t, again.ByLocale)
		})
	}
}

// Translating the held translations of an older prompt again is work.
func TestPlanUnder_TranslatesHeldTranslationsAgain(t *testing.T) {
	s := UpPlanScope{Locale: "nb", MissingTarget: 3, Drafts: 3, OlderPrompt: 2, OlderPromptTokens: 40,
		storedReady: unitKinds{missing: 3}, olderReady: unitKinds{missing: 2}, unlistedReady: 3}
	s.hold()
	s.ToTranslate = s.work().total()
	require.Equal(t, 3, s.Held)
	require.Zero(t, s.ToTranslate)

	plan := planUnder(UpPlanOutput{Totals: s, Scopes: []UpPlanScope{s}, FlowCallsProvider: true}, tool.OlderPromptRedraft)
	assert.Equal(t, 1, plan.Totals.Held)
	assert.Equal(t, 1, plan.Totals.HeldUnlisted)
	assert.Equal(t, 2, plan.Totals.ToTranslate)
	assert.Equal(t, 2, plan.Totals.AIRemaining)
	assert.Zero(t, plan.Totals.Drafts)
	assert.Equal(t, 40, plan.Totals.TokenEstimate)
	assert.Contains(t, formatPlanLine(plan), "2 block(s) missing")
}
