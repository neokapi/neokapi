package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreproj "github.com/neokapi/neokapi/core/project"
)

// savedRecipe writes a recipe with a bowrain block and returns its path.
func savedRecipe(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), coreproj.RecipeFileName)
	r := &Recipe{}
	r.Name = "app"
	r.Server = &ServerSpec{URL: "https://bowrain.example/acme/app"}
	require.NoError(t, SaveRecipe(path, r))
	return path
}

// A file a writer of fixed staged name left beside the recipe does not stop
// a save: the save stages under a fresh name, and leaves that file alone.
func TestSaveRecipe_ALeftoverStagedFileDoesNotBlockASave(t *testing.T) {
	path := savedRecipe(t)
	leftover := path + ".tmp"
	require.NoError(t, os.WriteFile(leftover, []byte("left behind\n"), 0o644))

	r, err := LoadRecipe(path)
	require.NoError(t, err)
	r.Name = "renamed"
	require.NoError(t, SaveRecipe(path, r))

	again, err := LoadRecipe(path)
	require.NoError(t, err)
	assert.Equal(t, "renamed", again.Name)
	require.NotNil(t, again.Server, "the bowrain block is written with the recipe")
	assert.Equal(t, "https://bowrain.example/acme/app", again.Server.URL)
	got, err := os.ReadFile(leftover)
	require.NoError(t, err)
	assert.Equal(t, "left behind\n", string(got), "the leftover is left as it is")
}

// A recipe saved after another writer changed the file since LoadRecipe read
// it is refused and writes nothing, as every recipe save is; a recipe built in
// memory is not written over a file that is there.
func TestSaveRecipe_IsGuardedLikeEveryRecipeSave(t *testing.T) {
	path := savedRecipe(t)
	r, err := LoadRecipe(path)
	require.NoError(t, err)

	other, err := LoadRecipe(path)
	require.NoError(t, err)
	other.Name = "changed elsewhere"
	require.NoError(t, SaveRecipe(path, other))

	r.Name = "stale"
	require.ErrorIs(t, SaveRecipe(path, r), coreproj.ErrRecipeChanged)
	now, err := LoadRecipe(path)
	require.NoError(t, err)
	assert.Equal(t, "changed elsewhere", now.Name, "the other writer's edit is kept")

	built := &Recipe{}
	built.Name = "built"
	require.ErrorIs(t, SaveRecipe(path, built), coreproj.ErrRecipeExists)
}

// The save keeps the comments of the recipe it writes over.
func TestSaveRecipe_KeepsTheRecipesComments(t *testing.T) {
	path := savedRecipe(t)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append([]byte("# Why this project exists.\n"), data...), 0o644))
	r, err := LoadRecipe(path)
	require.NoError(t, err)
	r.Name = "renamed"
	require.NoError(t, SaveRecipe(path, r))
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(got), "# Why this project exists.")
}
