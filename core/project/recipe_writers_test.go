package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// BindVoice writes the bound recipe beside the file and renames it into
// place, never into the file itself: a second name for the old file (a hard
// link) keeps the old bytes, and the recipe keeps its mode.
func TestBindVoice_ReplacesTheFileRatherThanWritingIntoIt(t *testing.T) {
	path := writeBindRecipe(t, "version: v1\nname: app\ndefaults:\n  source_language: en\n")
	require.NoError(t, os.Chmod(path, 0o600))
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	alias := filepath.Join(filepath.Dir(path), "alias.yaml")
	require.NoError(t, os.Link(path, alias))

	require.NoError(t, BindVoice(t.Context(), path, "", "house"))

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(got), "house")
	old, err := os.ReadFile(alias)
	require.NoError(t, err)
	assert.Equal(t, before, old, "the old file was replaced, not written into")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// SaveNew checks what it would write as a load checks a recipe: a template
// and a project that make a recipe no load accepts are refused, and nothing
// is written.
func TestSaveNew_RefusesARecipeNoLoadAccepts(t *testing.T) {
	path := filepath.Join(t.TempDir(), RecipeFileName)

	err := SaveNew(t.Context(), path, []byte("version: v9\nname: from a newer kapi\n"), nil)
	require.Error(t, err)
	assert.NoFileExists(t, path)

	err = SaveNew(t.Context(), path, []byte("# A tutorial.\nname: draft\n"), &KapiProject{Name: "app", Context: &ContextBackend{Backend: "dropbox"}})
	require.Error(t, err)
	assert.NoFileExists(t, path)

	require.NoError(t, SaveNew(t.Context(), path, []byte("# A tutorial.\nname: draft\n"), &KapiProject{Name: "app"}))
	got, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, "app", got.Name)
}
