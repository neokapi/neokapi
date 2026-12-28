package host

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// writeFolderTerms writes the terms.db that `kapi terms import` writes in the
// current folder outside a project, with a source that uses a forbidden term
// and a translation without the approved one.
func writeFolderTerms(t *testing.T) {
	t.Helper()
	writeNamedTermsStore(t, "terms.db",
		termtypes.Concept{ID: "dashboard", Terms: []termtypes.Term{
			{Text: "dashboard", Locale: model.LocaleEnglish, Status: model.TermPreferred},
			{Text: "flight deck", Locale: model.LocaleEnglish, Status: model.TermForbidden},
			{Text: "tableau de bord", Locale: model.LocaleFrench, Status: model.TermPreferred},
		}},
	)
	require.NoError(t, os.WriteFile("app.json", []byte(`{"title":"Open the dashboard, not the flight deck"}`), 0o644))
	require.NoError(t, os.WriteFile("app.fr.json", []byte(`{"title":"Ouvrez le panneau"}`), 0o644))
}

const folderTermsNote = "Using the terms in ./terms.db\n"

// Outside a project, the ./terms.db that `kapi terms import` writes governs a
// check with no --termstore, for the source and for a translation.
func TestCheckReadsTheTermsOfTheFolderOutsideAProject(t *testing.T) {
	isolateCheckExecution(t)
	t.Chdir(t.TempDir())
	writeFolderTerms(t)

	var stderr bytes.Buffer
	cmd := executionCommand(t)
	cmd.SetErr(&stderr)
	cmd.Flags().String("target", "app.fr.json", "")
	cmd.Flags().String("target-lang", "fr", "")
	cmd.Flags().String("termstore", "", "")
	report, err := (&App{SourceLang: "en"}).ComputeCheck(cmd, []string{"app.json"})
	require.NoError(t, err)

	rules := map[string]bool{}
	for _, f := range report.Findings {
		rules[f.Rule] = rules[f.Rule] || f.Fails
	}
	assert.True(t, rules["terms.vocabulary"], "the forbidden term in the source fails")
	assert.True(t, rules["terms.terminology"], "the missing rendering in the translation fails")
	assert.Equal(t, check.VerdictFailed, report.Verdict)
	require.Len(t, report.Execution.Contexts, 1)
	assert.True(t, report.Execution.Contexts[0].TermsApplied)
	assert.Equal(t, 1, strings.Count(stderr.String(), folderTermsNote), "one line states the file: %q", stderr.String())
}

// A folder with no terms.db has no terms, and a check creates no file there.
func TestCheckCreatesNoTermsStoreInTheFolder(t *testing.T) {
	isolateCheckExecution(t)
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("app.json", []byte(`{"title":"Open the flight deck"}`), 0o644))

	var stderr bytes.Buffer
	cmd := executionCommand(t)
	cmd.SetErr(&stderr)
	cmd.Flags().String("termstore", "", "")
	report, err := (&App{SourceLang: "en"}).ComputeCheck(cmd, []string{"app.json"})
	require.NoError(t, err)
	assert.Empty(t, report.Findings)
	assert.NotContains(t, stderr.String(), "terms.db")
	assert.NoFileExists(t, "terms.db")
}

// The terms of the folder reach a flow outside a project, so `kapi translate`
// sends them to the model, as with --termstore.
func TestRunBindings_TermsOfTheFolder(t *testing.T) {
	isolateCheckExecution(t)
	t.Chdir(t.TempDir())
	writeFolderTerms(t)

	bindings := func(a *App, flags ...string) (*ProjectBindings, string) {
		var stderr bytes.Buffer
		cmd := NewEnvCommand(t.Context(), "translate")
		cmd.SetErr(&stderr)
		AddProjectFlag(cmd)
		cmd.Flags().String("termstore", "", "")
		require.NoError(t, cmd.Flags().Parse(flags))
		return a.resolveRunBindings("app.json", cmd), stderr.String()
	}

	b, stderr := bindings(&App{SourceLang: "en", TargetLang: "fr"})
	require.NotNil(t, b)
	require.Len(t, b.termRules, 1)
	assert.Equal(t, "tableau de bord", b.termRules[0].Replacement)
	assert.Equal(t, folderTermsNote, stderr)

	_, stderr = bindings(&App{SourceLang: "en", TargetLang: "fr", Quiet: true})
	assert.Empty(t, stderr)

	b, stderr = bindings(&App{SourceLang: "en", TargetLang: "fr"}, "--termstore", "./other.db")
	assert.Nil(t, b, "--termstore wins over the store of the folder")
	assert.Contains(t, stderr, "./other.db")
	assert.NotContains(t, stderr, folderTermsNote)

	require.NoError(t, os.Remove("terms.db"))
	b, stderr = bindings(&App{SourceLang: "en", TargetLang: "fr"})
	assert.Nil(t, b)
	assert.Empty(t, stderr)
}

// In a project its own terms govern, whatever file is in the folder. A command
// that takes no --termstore, such as a check an agent asks for, reads no file
// of the folder either.
func TestResolveTermsStore_TheFolderOnlyOutsideAProject(t *testing.T) {
	isolateCheckExecution(t)
	root := t.TempDir()
	t.Chdir(root)
	writeFolderTerms(t)

	cmd := func(flags ...string) *EnvCommand {
		c := NewEnvCommand(t.Context(), "check")
		c.SetErr(&bytes.Buffer{})
		AddProjectFlag(c)
		c.Flags().String("termstore", "", "")
		require.NoError(t, c.Flags().Parse(flags))
		return c
	}
	sel, err := (&App{}).ResolveTermsStore(cmd(), project.GovernancePoint{})
	require.NoError(t, err)
	assert.Equal(t, "terms.db", sel.Path)
	assert.False(t, sel.Explicit)

	sel, err = (&App{}).ResolveTermsStore(NewEnvCommand(t.Context(), "mcp"), project.GovernancePoint{})
	require.NoError(t, err)
	assert.False(t, sel.Bound())

	recipe := filepath.Join(root, project.RecipeFileName)
	require.NoError(t, os.WriteFile(recipe, []byte("version: v1\nname: folder\nsource_language: en\n"), 0o644))
	sel, err = (&App{}).ResolveTermsStore(cmd("-p", recipe), project.GovernancePoint{})
	require.NoError(t, err)
	assert.True(t, sel.InProject())
}
