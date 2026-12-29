package commands

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestApplyFrameworkPreset_NeokapiI18nCleanLayout proves `kapi init --preset
// neokapi-i18n` scaffolds the clean nested layout: source KBF catalogs under
// i18n/src/ and per-locale targets under i18n/{lang}/. It then round-trips
// through InitProject so the cache directory and its ignore rule are asserted
// too.
func TestApplyFrameworkPreset_NeokapiI18nCleanLayout(t *testing.T) {
	recipe := &project.Recipe{}
	require.NoError(t, applyFrameworkPreset(recipe, "neokapi-i18n"))

	require.Len(t, recipe.Collections, 1)
	assert.Equal(t, "i18n/src/**/*.kbf.json", recipe.Collections[0].Path)
	assert.Equal(t, "i18n/{lang}/{path}.kbf.json", recipe.Collections[0].Target)
	require.NotNil(t, recipe.Collections[0].Format)
	assert.Equal(t, "kbf", recipe.Collections[0].Format.Name)
	assert.Nil(t, recipe.Defaults.Voice, "a voice is bound by name once the store holds one")

	dir := t.TempDir()
	proj, err := project.InitProject(t.Context(), dir, recipe)
	require.NoError(t, err)

	assert.NoDirExists(t, proj.StateDir(), "init writes no state into the checkout")
	assert.DirExists(t, proj.Layout.WorkDir(), "the checkout's state directory is created outside it")
	assert.Empty(t, proj.FlowsDirPath(), "init names no flows directory")
}

// The plugin's init proposes collections from the tree the way `kapi init`
// does, and leaves a recipe that already names some alone.
func TestProposeCollections_FillsAnEmptyRecipe(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Demo\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docs", "a.md"), []byte("# A\n"), 0o644))

	recipe := &project.Recipe{}
	proposed, err := proposeCollections(t.Context(), dir, recipe)
	require.NoError(t, err)
	require.Len(t, proposed, 2)
	var paths []string
	for _, c := range recipe.Collections {
		paths = append(paths, c.Path)
	}
	assert.Equal(t, []string{"README.md", "docs/*.md"}, paths)

	again, err := proposeCollections(t.Context(), dir, recipe)
	require.NoError(t, err)
	assert.Empty(t, again)
	assert.Len(t, recipe.Collections, 2)
}

// A folder of translations beside the documents goes under the recipe's
// exclude list, next to what the list already has.
func TestProposeCollections_LeavesTranslationsOut(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "help", "fr"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "help", "guide"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "help", "guide", "sync.md"), []byte("# Sync\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "help", "start.md"), []byte("# Start\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "help", "fr", "start.md"), []byte("# Début\n"), 0o644))

	recipe := &project.Recipe{}
	recipe.Defaults.Exclude = []string{"drafts/**"}
	proposed, err := proposeCollections(t.Context(), dir, recipe)
	require.NoError(t, err)
	require.Len(t, proposed, 1)
	assert.Equal(t, []string{"help/guide/sync.md", "help/start.md"}, proposed[0].Files)
	assert.Equal(t, []string{"drafts/**", "help/fr/**"}, recipe.Defaults.Exclude)
}
