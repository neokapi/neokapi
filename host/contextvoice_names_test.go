package host

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// namesVoice lists two names to keep, and a word to avoid whose replacement is
// one of them.
const namesVoice = `name: Names
terms:
  - term: kapi
    note: The command.
    do_not_translate: true
  - term: Acme Cloud
    do_not_translate: true
  - term: Acmecloud
    replacement: Acme Cloud
`

const namesRecipe = `version: v1
id: %s
name: names
defaults:
  source_language: en
  target_languages: [fr]
collections:
  - path: "docs/*.md"
    target: "docs/{lang}/*.md"
`

// namesProject is a project whose text uses both names, with a French
// translation that keeps one of them. Its voice file is written and not yet
// imported.
func namesProject(t *testing.T) (a *App, root, recipe string) {
	t.Helper()
	isolateCheckExecution(t)
	root = t.TempDir()
	recipe = filepath.Join(root, project.RecipeFileName)
	for path, content := range map[string]string{
		recipe:                                  strings.Replace(namesRecipe, "%s", projectIDFor("names"+t.Name()), 1),
		filepath.Join(root, "docs", "guide.md"): "Install kapi with Acme Cloud.\n",
		filepath.Join(root, "docs", "fr", "guide.md"): "Installez la commande avec Acme Cloud.\n",
		layoutVoicePath(t, root):                      namesVoice,
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	a = &App{SourceLang: "en"}
	a.InitRegistries()
	t.Cleanup(a.Shutdown)
	t.Chdir(root)
	return a, root, recipe
}

func importNames(t *testing.T, a *App, recipe string) (ContextImport, string) {
	t.Helper()
	res, err := a.ImportProjectContext(t.Context(), recipe, ContextImportRequest{})
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, res.FormatText(&out))
	return res, out.String()
}

// checkNames runs `kapi check` on one file of the project and returns its
// output with the error it exits with.
func checkNames(t *testing.T, a *App, recipe, path string) (string, error) {
	t.Helper()
	cmd := commitCommand(t, recipe)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := a.RunCheck(cmd, []string{path})
	return out.String(), err
}

func namedConcepts(t *testing.T, a *App, root string) []termtypes.Concept {
	t.Helper()
	w, err := a.Projector(t.Context(), root)
	require.NoError(t, err)
	concepts, err := w.Terms().Concepts(t.Context())
	require.NoError(t, err)
	return concepts
}

func heldName(t *testing.T, a *App, root, name string) (termtypes.Concept, termtypes.Term) {
	t.Helper()
	concepts := namedConcepts(t, a, root)
	ci := terms.IndexOfTerm(concepts, name, "en")
	require.GreaterOrEqual(t, ci, 0, "the store has %q", name)
	return concepts[ci], concepts[ci].Terms[terms.TermIndex(&concepts[ci], name, "en")]
}

// storeAsForbidden writes the names as kapi 1.5.1 stored them: a word to avoid
// with no replacement, in a concept with no do-not-translate marking. origin is
// the writer the project's history records.
func storeAsForbidden(t *testing.T, a *App, root string, origin projector.Origin, names ...string) {
	t.Helper()
	w, err := a.Projector(t.Context(), root)
	require.NoError(t, err)
	for _, name := range names {
		c, _ := heldName(t, a, root, name)
		c.DoNotTranslate = false
		c.Terms[terms.TermIndex(&c, name, "en")].Status = model.TermForbidden
		require.NoError(t, w.With(origin).Terms().AddConcept(t.Context(), c))
	}
}

// A name marked do_not_translate in a voice file is a name to keep: the import
// stores it as the preferred term with the marking, a text may use it, and the
// check of a translation reports where it is missing.
func TestImport_StoresANameToKeep(t *testing.T) {
	a, root, recipe := namesProject(t)
	importNames(t, a, recipe)

	for _, name := range []string{"kapi", "Acme Cloud"} {
		c, term := heldName(t, a, root, name)
		assert.Equal(t, model.TermPreferred, term.Status, name)
		assert.True(t, c.DoNotTranslate, name)
	}
	_, avoided := heldName(t, a, root, "Acmecloud")
	assert.Equal(t, model.TermForbidden, avoided.Status)

	out, err := checkNames(t, a, recipe, filepath.Join(root, "docs", "guide.md"))
	require.NoError(t, err, out)
	assert.NotContains(t, out, "Forbidden term")

	french := strings.Join(namesGate(t, a, root, recipe), "\n")
	assert.Contains(t, french, "kapi", "the translation lacks the name")
	assert.NotContains(t, french, "Acme Cloud", "the translation has the name")
}

// namesGate returns the messages of the terms check of the translations.
func namesGate(t *testing.T, a *App, root, recipe string) (msgs []string) {
	t.Helper()
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	gate, governed, err := a.verifyTerminology(commitCommand(t, recipe), proj, units, nil)
	require.NoError(t, err)
	assert.True(t, governed, "the names are checked in the translation")
	for _, f := range gate.Findings {
		msgs = append(msgs, f.Message)
	}
	return msgs
}

// kapi 1.5.1 stored such a name as a word to avoid. The same import corrects
// it, although the file is at the bytes the project has read, and a second one
// changes nothing.
func TestImport_CorrectsANameAnEarlierVersionStored(t *testing.T) {
	imported := projector.Origin{By: "import", Source: ".kapi/voice.yaml"}

	t.Run("the file is unchanged", func(t *testing.T) {
		a, root, recipe := namesProject(t)
		importNames(t, a, recipe)
		storeAsForbidden(t, a, root, imported, "kapi", "Acme Cloud")
		before := len(namedConcepts(t, a, root))
		_, err := checkNames(t, a, recipe, filepath.Join(root, "docs", "guide.md"))
		require.Error(t, err, "the project fails before the correction")

		res, out := importNames(t, a, recipe)
		assert.Equal(t, 2, res.CorrectedNames)
		assert.False(t, res.Read(), "the import reads no file again")
		assert.Contains(t, out, "2 names")

		for _, name := range []string{"kapi", "Acme Cloud"} {
			c, term := heldName(t, a, root, name)
			assert.Equal(t, model.TermPreferred, term.Status, name)
			assert.True(t, c.DoNotTranslate, name)
		}
		_, avoided := heldName(t, a, root, "Acmecloud")
		assert.Equal(t, model.TermForbidden, avoided.Status)
		assert.Len(t, namedConcepts(t, a, root), before, "no second concept")
		checked, err := checkNames(t, a, recipe, filepath.Join(root, "docs", "guide.md"))
		require.NoError(t, err, checked)

		res, out = importNames(t, a, recipe)
		assert.Zero(t, res.CorrectedNames)
		assert.NotContains(t, out, "names")
	})

	t.Run("the voice of a profile", func(t *testing.T) {
		a, root, recipe := namesProject(t)
		require.NoError(t, os.Remove(layoutVoicePath(t, root)))
		require.NoError(t, os.WriteFile(layoutVoicePath(t, root, "docs"), []byte(namesVoice), 0o644))
		importNames(t, a, recipe)
		storeAsForbidden(t, a, root, projector.Origin{By: "import", Source: ".kapi/profiles/docs/voice.yaml"}, "kapi")

		res, _ := importNames(t, a, recipe)
		assert.Equal(t, 1, res.CorrectedNames)
		c, term := heldName(t, a, root, "kapi")
		assert.Equal(t, model.TermPreferred, term.Status)
		assert.True(t, c.DoNotTranslate)
		assert.Equal(t, "docs", c.Profile(), "the name stays in its profile")
	})

	t.Run("kapi voice import", func(t *testing.T) {
		a, root, recipe := namesProject(t)
		importNames(t, a, recipe)
		storeAsForbidden(t, a, root, projector.Origin{By: "voice import"}, "kapi")

		n, reason := a.storeCarriedTerms(commitCommand(t, recipe), []coreprofile.TermRule{{Term: "kapi", DoNotTranslate: true}})
		assert.Equal(t, 1, n, reason)
		c, term := heldName(t, a, root, "kapi")
		assert.Equal(t, model.TermPreferred, term.Status)
		assert.True(t, c.DoNotTranslate)
	})

	t.Run("the file changed", func(t *testing.T) {
		a, root, recipe := namesProject(t)
		importNames(t, a, recipe)
		storeAsForbidden(t, a, root, imported, "kapi")
		require.NoError(t, os.WriteFile(layoutVoicePath(t, root), []byte(namesVoice+"  - term: utilize\n    replacement: use\n"), 0o644))

		importNames(t, a, recipe)
		c, term := heldName(t, a, root, "kapi")
		assert.Equal(t, model.TermPreferred, term.Status)
		assert.True(t, c.DoNotTranslate)
	})
}

// A person who changed the concept after the import decided it. The import
// leaves it, whether the file changed or not.
func TestImport_LeavesANameAPersonChanged(t *testing.T) {
	for name, origin := range map[string]projector.Origin{
		"edited in the project's terms": {By: "apply"},
		"read from another file":        {By: "import", Source: ".kapi/terms.json"},
	} {
		t.Run(name, func(t *testing.T) {
			a, root, recipe := namesProject(t)
			importNames(t, a, recipe)
			storeAsForbidden(t, a, root, projector.Origin{By: "import", Source: ".kapi/voice.yaml"}, "kapi")
			// The later write changes the concept, so the history has it.
			w, err := a.Projector(t.Context(), root)
			require.NoError(t, err)
			c, _ := heldName(t, a, root, "kapi")
			c.Definition = "Write the product's name in full."
			require.NoError(t, w.With(origin).Terms().AddConcept(t.Context(), c))

			for _, file := range []string{namesVoice, namesVoice + "  - term: utilize\n    replacement: use\n"} {
				require.NoError(t, os.WriteFile(layoutVoicePath(t, root), []byte(file), 0o644))
				res, _ := importNames(t, a, recipe)
				assert.Zero(t, res.CorrectedNames)
				c, term := heldName(t, a, root, "kapi")
				assert.Equal(t, model.TermForbidden, term.Status)
				assert.False(t, c.DoNotTranslate)
			}
		})
	}
}
