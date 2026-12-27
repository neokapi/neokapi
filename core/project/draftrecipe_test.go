package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A recipe held for a folder is read in place of the file it does not have,
// until the file is written or the hold ends.
func TestHoldDraft(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, RecipeFileName)
	_, err := Load(path)
	require.ErrorIs(t, err, os.ErrNotExist)

	release := HoldDraft(path, []byte("version: v1\nname: held\n"))
	assert.True(t, IsDraft(path))
	loaded, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, "held", loaded.Name)
	assert.NoFileExists(t, path)
	assert.False(t, IsDraft(filepath.Join(t.TempDir(), RecipeFileName)), "the recipe of another folder is not held")

	require.NoError(t, os.WriteFile(path, []byte("version: v1\nname: written\n"), 0o600))
	assert.False(t, IsDraft(path), "a written recipe is no draft")
	loaded, err = Load(path)
	require.NoError(t, err)
	assert.Equal(t, "written", loaded.Name)

	require.NoError(t, os.Remove(path))
	release()
	assert.False(t, IsDraft(path))
	_, err = Load(path)
	require.ErrorIs(t, err, os.ErrNotExist)
}
