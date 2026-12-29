package host

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
)

// writeVoiceProject is a project with one English text and its French
// translation, whose voice avoids "panier" and sets locales.
func writeVoiceProject(t *testing.T, locales string) string {
	t.Helper()
	isolateCheckExecution(t)
	root := t.TempDir()
	writeFixtureFile(t, root, "kapi.yaml", "version: v1\nname: store\ndefaults:\n  source_language: en\n  target_languages: [fr]\n  voice: {profile: house}\n"+
		"collections:\n  - name: app\n    path: en/app.json\n    target: \"{lang}/app.json\"\n")
	writeFixtureFile(t, root, "en/app.json", `{"empty": "Simply open your basket"}`)
	writeFixtureFile(t, root, "fr/app.json", `{"empty": "Ouvrez simplement votre panier"}`)
	writeFixtureFile(t, root, ".kapi/voice.yaml", "id: house\nname: House\nstyle:\n  prohibited_patterns:\n    - {regex: panier, description: A word of the voice}\n"+locales)
	readProjectContext(t, root)
	return root
}

// patternsOn is what each surface that checks a translation reports on the
// French translation for the voice, and whether it fails.
func patternsOn(t *testing.T, root string) map[string][]bool {
	t.Helper()
	recipe := filepath.Join(root, "kapi.yaml")
	out := map[string][]bool{}
	add := func(surface, rule, message string, fails bool) {
		if strings.HasPrefix(rule, "voice.") || rule == string(profile.DimensionStyle) {
			assert.Contains(t, message, "Plays the task down", surface)
			assert.Contains(t, message, "fr", surface)
			out[surface] = append(out[surface], fails)
		}
	}
	run := projectCheckOf(t, root)
	for _, d := range run.Files[0].Targets[0].Findings {
		add("project check", d.Rule, d.Message, d.Fails)
	}

	cmd := executionCommand(t)
	AddProjectFlag(cmd)
	cmd.Flags().String("target", "", "")
	cmd.Flags().String("target-lang", "", "")
	for flag, value := range map[string]string{"project": recipe, "target": filepath.Join(root, "fr", "app.json"), "target-lang": "fr"} {
		require.NoError(t, cmd.Flags().Set(flag, value))
	}
	report, err := (&App{}).ComputeCheck(cmd, []string{filepath.Join(root, "en", "app.json")})
	require.NoError(t, err)
	for _, d := range report.Findings {
		assert.Nil(t, d.Location.Anchor, "an anchor is over the original")
		add("kapi check --target", d.Rule, d.Message, d.Fails)
	}

	gate, ok := gateByName(shipCheck(t, root, nil), gateVoice)
	require.True(t, ok)
	for _, f := range gate.Findings {
		assert.Equal(t, "fr/app.json", f.File)
		assert.Equal(t, "fr", f.Locale)
		add("ship gate", f.Rule, f.Message, f.Fails)
	}
	fails := false
	for _, f := range out["ship gate"] {
		fails = fails || f
	}
	assert.Equal(t, !fails, gate.Pass)

	a := &App{}
	defer a.Shutdown()
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	require.Len(t, units, 1)
	blocks, _, err := a.bilingualBlocks(t.Context(), units[0])
	require.NoError(t, err)
	for _, f := range a.NewReviewPointResolver(bindingsCmd(t, recipe), root).
		DocumentChecks(t.Context(), units[0].Collection, units[0].SourcePath, "en", "fr", blocks).Findings(t.Context(), blocks[0]) {
		assert.True(t, f.Target)
		add("review", f.Category, f.Message, f.Fails)
	}
	return out
}

// A translation is held to the patterns the voice sets for its language, on
// every surface. The voice's own list is written for the original and is not
// applied to it.
func TestPatternsOfALanguageInACheckOfATranslation(t *testing.T) {
	const pattern = "      - {regex: '\\bsimplement\\b', description: Plays the task down"
	for _, tt := range []struct {
		name, locales string
		reported      bool
		fails         bool
	}{
		{"a pattern that fails", "locales:\n  fr:\n    prohibited_patterns:\n" + pattern + ", fails: true}\n", true, true},
		{"a pattern that reports", "locales:\n  fr:\n    prohibited_patterns:\n" + pattern + "}\n", true, false},
		{"a pattern of another language", "locales:\n  de:\n    prohibited_patterns:\n" + pattern + ", fails: true}\n", false, false},
		{"a pattern of a region", "locales:\n  fr-CA:\n    prohibited_patterns:\n" + pattern + ", fails: true}\n", false, false},
		{"an empty list", "locales:\n  fr:\n    prohibited_patterns: []\n", false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := writeVoiceProject(t, tt.locales)
			want := map[string][]bool{}
			if tt.reported {
				for _, surface := range []string{"project check", "kapi check --target", "ship gate", "review"} {
					want[surface] = []bool{tt.fails}
				}
			}
			assert.Equal(t, want, patternsOn(t, root))
			assert.Equal(t, tt.fails, failingUnits(t, root) == 1)
		})
	}
}

// Words a file marks as another language are held to the patterns the voice
// sets for that language, and to none of the voice's own.
func TestPatternsOfALanguageInMarkedWords(t *testing.T) {
	isolateCheckExecution(t)
	dir := t.TempDir()
	src := writeCheckInput(t, dir, "page.html", `<!DOCTYPE html><html lang="en"><body>`+
		`<p>He wrote <q lang="de">Das geht einfach, simply so</q> on the wall.</p><p>It is einfach and simply good.</p></body></html>`)
	voice := writeCheckInput(t, dir, "voice.yaml", "id: v\nname: V\nstyle:\n  prohibited_patterns:\n    - {regex: '\\bsimply\\b', description: Filler}\n"+
		"locales:\n  de:\n    prohibited_patterns:\n      - {regex: '\\beinfach\\b', description: Füllwort, fails: true}\n")
	cmd := executionCommand(t)
	cmd.Flags().String("profile-file", voice, "")
	report, err := (&App{SourceLang: "en"}).ComputeCheck(cmd, []string{src})
	require.NoError(t, err)

	type found struct {
		quote, language string
		fails           bool
	}
	var got []found
	for _, d := range report.Findings {
		if strings.HasPrefix(d.Rule, "voice.") {
			got = append(got, found{d.Location.Snippet, d.Metadata[profile.MetaLanguage], d.Fails})
		}
	}
	assert.ElementsMatch(t, []found{{"einfach", "de", true}, {"simply", "", false}}, got)
	assert.Equal(t, check.VerdictFailed, report.Verdict)
}

// A translation that a person or an agent writes is recorded with the language
// its context was resolved for, as the one of a producer is. A copied one keeps
// what the record has.
func TestEditTransitionRecordsTheLanguageOfTheContext(t *testing.T) {
	b := model.NewBlock("a", "Open your cart")
	b.SetTargetText("nb", "Åpne handlekurven")
	written := change.Transition{
		Ref: change.Ref{Block: "a", Edition: model.Variant("nb")}, Role: change.RoleDerived,
		BeforeRev: model.AbsentRevision, AfterRev: "r1", Block: b, Governing: "fp",
	}
	got := editTransition(written, keptRuns{}).Producer
	require.NotNil(t, got)
	assert.Equal(t, "fp", got.ContextFingerprint)
	assert.Equal(t, model.LocaleID("nb"), got.VoiceLocale)

	ungoverned := written
	ungoverned.Governing = ""
	if p := editTransition(ungoverned, keptRuns{}).Producer; p != nil {
		assert.Empty(t, p.VoiceLocale)
	}
	assert.Equal(t, model.LocaleID("nb"), copiedProducer(got, model.Origin{Kind: model.OriginAI}).VoiceLocale)
}
