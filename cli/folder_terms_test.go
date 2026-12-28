package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// TestCommandsUseTheTermsOfTheFolder: `kapi terms import` outside a project
// writes ./terms.db, and each command that takes --termstore reads it there
// with no flag, as it does with --termstore ./terms.db. It prints the file it
// uses, once, on stderr. With --term-rules the rules of that file replace the
// store.
func TestCommandsUseTheTermsOfTheFolder(t *testing.T) {
	run := func(t *testing.T, args ...string) (stdout, stderr string) {
		t.Helper()
		root := &cobra.Command{Use: "kapi", SilenceUsage: true, SilenceErrors: true}
		app := processOnlyApp(t)
		defer app.Shutdown()
		AddCommandGroups(app, root)
		root.AddCommand(NewToolCommands(app)...)
		root.AddCommand(NewCheckCmd(app), NewFixCmd(app))
		var out, errOut bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetArgs(append(args, "--source-lang", "en"))
		// A tool prints its findings on the process's own stdout. A check that
		// finds something returns an error.
		printed, _ := captureStdout(t, root.Execute)
		return printed + out.String(), errOut.String()
	}
	const note = "Using the terms in ./terms.db\n"

	for name, tc := range map[string]struct {
		args  []string
		finds string
	}{
		"exec term-check": {
			args:  []string{"exec", "term-check", "app.json", "--target", "app.fr.json", "--target-lang", "fr"},
			finds: `required translation "tableau de bord" missing`,
		},
		"check of a source": {
			args:  []string{"check", "app.json"},
			finds: `"flight deck"`,
		},
		"check of a translation": {
			args:  []string{"check", "app.json", "--target", "app.fr.json", "--target-lang", "fr"},
			finds: `required translation "tableau de bord" missing`,
		},
		"fix": {
			args:  []string{"fix", "app.json", "--dry-run"},
			finds: `+{"title":"Open the dashboard, not the dashboard"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("KAPI_NO_PROJECT", "1")
			t.Chdir(t.TempDir())
			require.NoError(t, os.WriteFile("app.json", []byte(`{"title":"Open the dashboard, not the flight deck"}`), 0o644))
			require.NoError(t, os.WriteFile("app.fr.json", []byte(`{"title":"Ouvrez le panneau"}`), 0o644))

			out, stderr := run(t, tc.args...)
			assert.NotContains(t, out, tc.finds, "a folder without terms")
			assert.NotContains(t, stderr, "terms.db")
			assert.NoFileExists(t, "terms.db")

			store, err := terms.NewSQLiteStore("terms.db")
			require.NoError(t, err)
			require.NoError(t, store.AddConcept(t.Context(), termtypes.Concept{ID: "dashboard", Terms: []termtypes.Term{
				{Text: "dashboard", Locale: model.LocaleEnglish, Status: model.TermPreferred},
				{Text: "flight deck", Locale: model.LocaleEnglish, Status: model.TermForbidden},
				{Text: "tableau de bord", Locale: model.LocaleFrench, Status: model.TermPreferred},
			}}))
			require.NoError(t, store.Close())

			out, stderr = run(t, tc.args...)
			assert.Contains(t, out, tc.finds)
			assert.Equal(t, 1, strings.Count(stderr, note), "stderr: %q", stderr)

			named, stderr := run(t, append(tc.args, "--termstore", "./terms.db")...)
			assert.Equal(t, named, out, "the same result as with the flag")
			assert.NotContains(t, stderr, note)
		})
	}

	t.Run("--term-rules replaces the store", func(t *testing.T) {
		t.Setenv("KAPI_NO_PROJECT", "1")
		t.Chdir(t.TempDir())
		require.NoError(t, os.WriteFile("app.json", []byte(`{"title":"Open the dashboard"}`), 0o644))
		require.NoError(t, os.WriteFile("app.fr.json", []byte(`{"title":"Ouvrez le panneau"}`), 0o644))
		require.NoError(t, os.WriteFile("rules.yaml", []byte("term_rules:\n  - term: dashboard\n    replacement: panneau\n"), 0o644))
		store, err := terms.NewSQLiteStore("terms.db")
		require.NoError(t, err)
		require.NoError(t, store.AddConcept(t.Context(), termtypes.Concept{ID: "dashboard", Terms: []termtypes.Term{
			{Text: "dashboard", Locale: model.LocaleEnglish, Status: model.TermPreferred},
			{Text: "tableau de bord", Locale: model.LocaleFrench, Status: model.TermPreferred},
		}}))
		require.NoError(t, store.Close())
		out, stderr := run(t, "exec", "term-check", "app.json", "--target", "app.fr.json", "--target-lang", "fr", "--term-rules", "rules.yaml")
		assert.NotContains(t, out, "tableau de bord")
		assert.NotContains(t, stderr, note)
	})
}
