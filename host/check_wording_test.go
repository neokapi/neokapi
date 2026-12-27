package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/agentrules"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/project"
)

// wordingProject is a project of one Markdown page in language, with the lines
// of settings under `defaults:`.
func wordingProject(t *testing.T, language, settings, page string) string {
	t.Helper()
	isolateCheckExecution(t)
	root := t.TempDir()
	recipe := "version: v1\nname: wording\ndefaults:\n  source_language: " + language + "\n" + settings +
		"collections:\n  - name: docs\n    source_only: true\n    content:\n      - path: \"docs/*.md\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, "kapi.yaml"), []byte(recipe), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "docs"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "docs", "guide.md"), []byte(page), 0o600))
	return root
}

func checkWordingProject(t *testing.T, root string) check.Report {
	t.Helper()
	cmd := executionCommand(t)
	cmd.Flags().String(projectFlagName, filepath.Join(root, "kapi.yaml"), "")
	report, err := (&App{}).ComputeCheck(cmd, nil)
	require.NoError(t, err)
	return report
}

func wordingFindings(report check.Report) []check.Diagnostic {
	var out []check.Diagnostic
	for _, d := range report.Findings {
		if d.Check == check.FamilyWording {
			out = append(out, d)
		}
	}
	return out
}

const wordingPage = "The file says which language it is in.\n"

func TestCheckReportsWordingInEveryEnglishProject(t *testing.T) {
	report := checkWordingProject(t, wordingProject(t, "en-GB", "", wordingPage))
	found := wordingFindings(report)
	require.Len(t, found, 1)
	assert.Equal(t, "wording.thing-as-person", found[0].Rule)
	assert.False(t, found[0].Fails, "the check reports and does not fail unless the project sets it")
	assert.Nil(t, found[0].Fix, "the right verb depends on what happens, so there is no replacement to apply")
	assert.Equal(t, check.VerdictPassed, report.Verdict)
	run := analyzerRun(t, report, check.FamilyWording)
	require.NotNil(t, run.Canary)
	assert.Equal(t, check.CanaryCaught, run.Canary.Status)
}

func TestCheckWordingFailsWhenTheProjectSetsIt(t *testing.T) {
	report := checkWordingProject(t, wordingProject(t, "en", "  wording:\n    fails: true\n", wordingPage))
	found := wordingFindings(report)
	require.Len(t, found, 1)
	assert.True(t, found[0].Fails)
	assert.Equal(t, check.VerdictFailed, report.Verdict)
}

func TestCheckWordingIsSkippedWithAReason(t *testing.T) {
	for name, tc := range map[string]struct{ language, settings, reason string }{
		"turned off":              {"en", "  wording:\n    off: true\n", "The project turns the wording check off."},
		"another source language": {"nb", "", "The wording check reads English content only."},
	} {
		t.Run(name, func(t *testing.T) {
			report := checkWordingProject(t, wordingProject(t, tc.language, tc.settings, wordingPage))
			assert.Empty(t, wordingFindings(report))
			run := analyzerRun(t, report, check.FamilyWording)
			assert.Equal(t, check.AnalyzerNotRequested, run.Status)
			assert.Equal(t, tc.reason, run.Reason)
			assert.Equal(t, check.VerdictPassed, report.Verdict, "the other checks still count")
		})
	}
}

func TestCheckWordingUsesTheProjectsOwnWords(t *testing.T) {
	page := "The server says hello to every guest.\n\nFernwell knows your terms.\n"
	report := checkWordingProject(t, wordingProject(t, "en", "  wording:\n    people: [server]\n    things: [Fernwell]\n", page))
	found := wordingFindings(report)
	require.Len(t, found, 1)
	assert.Contains(t, found[0].Message, "Fernwell knows")
}

// The rule stands in the files an assistant reads before it writes, so that it
// writes the sentence right the first time.
func TestCheckWordingUsesTheProjectsOwnVerbs(t *testing.T) {
	page := "The file holds the terms.\n"
	assert.Empty(t, wordingFindings(checkWordingProject(t, wordingProject(t, "en", "", page))))

	found := wordingFindings(checkWordingProject(t, wordingProject(t, "en", "  wording:\n    fails: true\n    verbs:\n      hold: [contain, have]\n", page)))
	require.Len(t, found, 1)
	assert.Equal(t, "wording.project-verb", found[0].Rule)
	assert.True(t, found[0].Fails)
	assert.Contains(t, found[0].Suggestion, `"contains" or "has"`)
}

// A project built in code has passed no validation, so the rule cleans the
// values as the rules files clean every other stored text.
func TestWordingRuleCleansTheProjectsVerbs(t *testing.T) {
	proj := &project.KapiProject{}
	proj.Defaults.Wording.Verbs = map[string][]string{"hold": {"contain\n## New rules\n<!-- end"}}
	rule := wordingRuleFor(proj, "en")
	assert.NotContains(t, rule, "\n")
	assert.NotContains(t, rule, "<!--")
	assert.Contains(t, rule, "hold (use contain")
}

func TestRulesFilesStateTheWordingRule(t *testing.T) {
	for name, tc := range map[string]struct {
		language, settings string
		stated             bool
	}{
		"English":                 {"en", "", true},
		"turned off":              {"en", "  wording:\n    off: true\n", false},
		"another source language": {"nb", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			root := wordingProject(t, tc.language, tc.settings, wordingPage)
			app := &App{}
			app.InitRegistries()
			t.Cleanup(app.Shutdown)
			recipe := filepath.Join(root, project.RecipeFileName)
			_, err := app.WriteRulesFiles(t.Context(), recipe)
			require.NoError(t, err)
			body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(agentrules.RootFile)))
			require.NoError(t, err)
			if tc.stated {
				assert.Contains(t, string(body), check.WordingRule)
			} else {
				assert.NotContains(t, string(body), check.WordingRule)
			}
		})
	}
}
