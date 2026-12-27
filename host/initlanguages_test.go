package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/project"
)

func TestTranslatedFolders(t *testing.T) {
	for _, tc := range []struct {
		name   string
		files  string
		source string
		want   []string
	}{
		{"a language beside the originals", "help/start.md help/fr/start.md", "en", []string{"help/fr"}},
		{"a language beside the source language", "help/en/start.md help/fr/start.md help/pt-BR/start.md", "en", []string{"help/fr", "help/pt-BR"}},
		{"the source language spelled with its region", "help/en_US/start.md help/fr/start.md", "en-US", []string{"help/fr"}},
		{"at the root", "start.md fr/start.md", "en", []string{"fr"}},
		{"a language that has fewer files", "help/a.md help/b.md help/fr/b.md", "en", []string{"help/fr"}},
		{"a language with a page of its own", "help/a.md help/fr/a.md help/fr/legal.md", "en", []string{"help/fr"}},
		{"under a folder of languages", "docs/a.md i18n/fr/docs/current/a.md", "en", []string{"i18n/fr"}},
		{"an index page in a folder", "help/guide/index.md help/fr/guide/index.md", "en", []string{"help/fr"}},
		{"the source is another language", "hilfe/start.md hilfe/en/start.md", "de", []string{"hilfe/en"}},

		{"the source language", "help/start.md help/en/start.md", "en", nil},
		{"a variety of the source language", "help/start.md help/en-GB/start.md", "en", nil},
		{"a department", "docs/index.md docs/it/index.md docs/hr/index.md docs/hr/leave.md", "en", nil},
		{"a department with one name in common", "docs/start.md docs/it/start.md docs/it/vpn.md docs/it/mail.md", "en", nil},
		{"a folder that is no language", "docs/usage.md docs/api/usage.md docs/cli/usage.md docs/ui/usage.md", "en", nil},
		{"a language with no original", "docs/start.md docs/fr/bienvenue.md", "en", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, translatedFolders(strings.Fields(tc.files), tc.source))
		})
	}
}

// A folder of translations is left out of the originals, in the proposal and in
// the project manifest, and a project made from it counts each text once.
func TestInitProject_LeavesTranslatedFoldersOut(t *testing.T) {
	devenvtest.DataRoot(t)
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"help/start.md":         "# Start\n\nOpen the app.\n",
		"help/guide/sync.md":    "# Sync\n",
		"help/fr/start.md":      "# Début\n\nOuvrez l'application.\n",
		"help/fr/guide/sync.md": "# Synchronisation\n",
		"help/nb/start.md":      "# Start her\n",
		"fr/LISEZMOI.md":        "# Lisez-moi\n",
	})

	res, err := InitProject(root, InitOptions{Name: "help"})
	require.NoError(t, err)
	require.Equal(t, []string{"fr/*.md", "help/**/*.md"}, paths(res.Collections))
	help := res.Collections[1]
	assert.Equal(t, []string{"help/guide/sync.md", "help/start.md"}, help.Files)
	assert.Equal(t, []string{"help/fr/**", "help/nb/**"}, help.Exclude)
	assert.Equal(t, "help/: 2 Markdown files", help.Reason)

	recipe, err := os.ReadFile(filepath.Join(root, project.RecipeFileName))
	require.NoError(t, err)
	assert.Contains(t, string(recipe), `  # Folders of translations. kapi does not read these files as originals.
  exclude:
    - "help/fr/**"
    - "help/nb/**"
`)
	proj, err := project.Load(filepath.Join(root, project.RecipeFileName))
	require.NoError(t, err)
	assert.Equal(t, []string{"help/fr/**", "help/nb/**"}, proj.Defaults.Exclude)

	a := &App{}
	a.InitRegistries()
	resolved, err := project.NewProjectContext(proj, filepath.Join(root, project.RecipeFileName)).ResolveContent(a.FormatReg)
	require.NoError(t, err)
	assert.Len(t, resolved, 3, "the two originals and the page nothing pairs with an original")

	again, err := InitProject(root, InitOptions{Name: "help"})
	require.NoError(t, err)
	assert.Empty(t, again.Uncovered, "a second run proposes nothing for the translations")
}

// Where every original is in one folder, its glob matches no folder below it, so
// there is nothing to exclude.
func TestProposeCollections_FlatDocumentsBesideTranslations(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"help/start.md": "# Start\n", "help/fr/start.md": "# Début\n"})
	got := proposeFor(t, root, ProposeOptions{})
	require.Equal(t, []string{"help/*.md"}, paths(got))
	assert.Equal(t, []string{"help/start.md"}, got[0].Files)
	assert.Empty(t, got[0].Exclude)
}

// A tree with no translations gets no exclude list.
func TestScaffoldRecipe_NoExcludeWithoutTranslations(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"docs/start.md": "# Start\n", "docs/api/start.md": "# API\n"})
	got := proposeFor(t, root, ProposeOptions{})
	require.Len(t, got, 1)
	assert.Empty(t, got[0].Exclude)
	assert.NotContains(t, string(ScaffoldRecipe("docs", project.NewID(), "en", nil, got)), "exclude")
}
