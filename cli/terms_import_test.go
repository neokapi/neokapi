package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTermsImport_Monolingual drives `kapi terms import --monolingual`
// over a single-locale term[, definition] CSV and asserts the concepts land as
// one-term records (no translation pair) — the path that wires
// CSVImportOptions.Monolingual through from the CLI flag.
func TestTermsImport_Monolingual(t *testing.T) {
	dir := t.TempDir()
	csvPath := filepath.Join(dir, "vocab.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("term,definition\nBowrain,The context graph across projects\non-brand,Consistent with the voice profile\n"), 0o644))

	dbPath := filepath.Join(dir, "terms.db")
	a := &App{}
	cmd := newTermsImportCmd(a)
	AddResourceFlags(cmd)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{csvPath, "-s", "en", "--monolingual", "--header", "--file", dbPath})
	require.NoError(t, cmd.Execute())

	ctx := context.Background()
	total, err := openTermsFile(t, dbPath).Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, total, "both monolingual rows should import")

	// Each concept carries a single source-locale term — no translation pair.
	concepts, err := openTermsFile(t, dbPath).Concepts(ctx)
	require.NoError(t, err)
	require.Len(t, concepts, 2)
	for _, c := range concepts {
		require.Len(t, c.Terms, 1, "monolingual concept %s should carry one term", c.ID)
		assert.Equal(t, model.LocaleID("en"), c.Terms[0].Locale)
	}

	// The imported term is found by its source text and keeps its definition.
	matches, err := openTermsFile(t, dbPath).Lookup(ctx, "Bowrain", terms.LookupOptions{SourceLocale: model.LocaleID("en")})
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, "The context graph across projects", matches[0].Concept.Definition)
	assert.Len(t, matches[0].Concept.Terms, 1)
}

// TestTermsImport_BilingualUnchanged confirms the default (no --monolingual)
// CSV path still imports source/target term pairs.
func TestTermsImport_BilingualUnchanged(t *testing.T) {
	dir := t.TempDir()
	csvPath := filepath.Join(dir, "terms.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("dashboard,tableau de bord\nsettings,paramètres\n"), 0o644))

	dbPath := filepath.Join(dir, "terms.db")
	a := &App{}
	cmd := newTermsImportCmd(a)
	AddResourceFlags(cmd)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{csvPath, "-s", "en", "-t", "fr", "--file", dbPath})
	require.NoError(t, cmd.Execute())

	ctx := context.Background()
	matches, err := openTermsFile(t, dbPath).Lookup(ctx, "dashboard", terms.LookupOptions{
		SourceLocale: model.LocaleID("en"),
		TargetLocale: model.LocaleID("fr"),
	})
	require.NoError(t, err)
	require.Len(t, matches, 1)
	// Bilingual concept keeps both the source and the target term.
	assert.Len(t, matches[0].Concept.Terms, 2)
	assert.NotContains(t, out.String(), "other forms", "a check finds dashboards")
}

// An import ends with the number of English words to avoid that have forms nobody
// listed. One that changes nothing does not.
func TestTermsImport_CountsUnlistedForms(t *testing.T) {
	dir := t.TempDir()
	csvPath := filepath.Join(dir, "words.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("term,definition,status\nguest,A person who stays,preferred\nclient,,forbidden\n"), 0o644))
	cmd := newTermsImportCmd(&App{})
	AddResourceFlags(cmd)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{csvPath, "--monolingual", "--header", "-s", "en", "--file", filepath.Join(dir, "terms.db")})
	line := "1 English term has other forms that a check does not find. See them with kapi terms expand --locale en --dry-run.\n"
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), line)
	out.Reset()
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "0 added, 0 changed")
	assert.NotContains(t, out.String(), line)
}

// TestTermsImport_AdvisoryIntoTheProjectIsLogged imports with --advisory into a
// project's own terms store: the concept lands advisory, and the write is an
// operation in the log, so a rebuild keeps it.
func TestTermsImport_AdvisoryIntoTheProjectIsLogged(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "kapi.yaml"), []byte("version: v1\nname: advisory-import\n"), 0o644))
	csvPath := filepath.Join(root, "words.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("term,definition\nutilize,say use\n"), 0o644))
	t.Chdir(root)
	// One workspace for the project and for reading its log back.
	t.Setenv(host.EnvDataDir, t.TempDir())

	a := &App{}
	defer a.Shutdown()
	cmd := newTermsImportCmd(a)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{csvPath, "-s", "en", "--monolingual", "--header", "--advisory"})
	require.NoError(t, cmd.Execute())

	ctx := t.Context()
	db, err := a.ProjectDB(ctx, root)
	require.NoError(t, err)
	assert.Contains(t, out.String(), "into the project's terms (total: 1)", "the import states the store the concepts went to")
	concepts, err := db.Terms().Concepts(ctx)
	require.NoError(t, err)
	require.Len(t, concepts, 1)
	assert.True(t, concepts[0].Advisory)

	ws, err := a.Workspace(ctx)
	require.NoError(t, err)
	ops, err := ws.Ops(ctx, 0, 100)
	require.NoError(t, err)
	var logged bool
	for _, op := range ops {
		if op.Kind == projector.KindTerms {
			logged = true
			assert.Contains(t, string(op.Payload), `"advisory":true`)
		}
	}
	assert.True(t, logged, "the import is an operation in the log")
}

// openTermsFile opens the standalone terms store an import wrote, closed with
// the test.
func openTermsFile(t *testing.T, path string) *terms.SQLiteStore {
	t.Helper()
	tb, err := terms.NewSQLiteStore(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tb.Close() })
	return tb
}

// A list for each language, imported in turn, gives the concepts both translations. The
// command says how many terms it added.
func TestTermsImport_AListForEachLanguage(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "terms.db")
	for _, list := range []struct{ language, translation, says string }{
		{"nb", "brygge", "Terms: 2 added, 0 changed, 0 already there"},
		{"fr", "jetée", "Terms: 1 added, 0 changed, 1 already there"},
	} {
		path := filepath.Join(dir, list.language+".csv")
		require.NoError(t, os.WriteFile(path, []byte("pier,"+list.translation+"\n"), 0o644))
		cmd := newTermsImportCmd(&App{})
		AddResourceFlags(cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{path, "-s", "en", "-t", list.language, "--file", dbPath})
		require.NoError(t, cmd.Execute())
		assert.Contains(t, out.String(), list.says)
	}
	concepts, err := openTermsFile(t, dbPath).Concepts(t.Context())
	require.NoError(t, err)
	require.Len(t, concepts, 1)
	for _, list := range []struct{ language, translation string }{{"en", "pier"}, {"nb", "brygge"}, {"fr", "jetée"}} {
		assert.GreaterOrEqual(t, terms.TermIndex(&concepts[0], list.translation, model.LocaleID(list.language)), 0, list.translation)
	}
}

// The names in the first row of a CSV place its columns, with and without
// --header.
func TestTermsImport_ColumnsByName(t *testing.T) {
	for name, flags := range map[string][]string{"with --header": {"--header"}, "without it": nil} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			csvPath, dbPath := filepath.Join(dir, "terms.csv"), filepath.Join(dir, "terms.db")
			require.NoError(t, os.WriteFile(csvPath, []byte("definition,target,source\nA place to moor,poste,berth\n"), 0o600))
			cmd := newTermsImportCmd(&App{})
			AddResourceFlags(cmd)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{csvPath, "-s", "en", "-t", "fr", "--file", dbPath}, flags...))
			require.NoError(t, cmd.Execute())

			concepts, err := openTermsFile(t, dbPath).Concepts(context.Background())
			require.NoError(t, err)
			require.Len(t, concepts, 1)
			assert.Equal(t, "A place to moor", concepts[0].Definition)
			require.Len(t, concepts[0].Terms, 2)
			assert.Equal(t, "berth", concepts[0].Terms[0].Text)
			assert.Equal(t, "poste", concepts[0].Terms[1].Text)
		})
	}
}
