package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContextBackendValidateTakesLocalAndBowrain(t *testing.T) {
	for _, spec := range []*ContextBackend{
		nil,
		{},
		{Backend: ContextBackendLocal},
		{Backend: ContextBackendVenue},
	} {
		require.NoError(t, spec.Validate(), "%+v", spec)
	}
	err := (&ContextBackend{Backend: "dropbox"}).Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "use local or server")
}

// The block takes backend alone: a location a retired backend read fails the
// recipe, naming the key.
func TestRecipeContextBlockTakesBackendAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), RecipeFileName)
	recipe := "version: v1\nname: app\ncontext:\n  backend: local\n  path: /srv/team\n"
	require.NoError(t, os.WriteFile(path, []byte(recipe), 0o644))

	_, err := Load(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "context.path: is not a key of the context block")
}

// A recipe that names a retired backend fails to load, and the error names
// the two backends that replace it. Nothing maps it onto another backend.
func TestRecipeNamingARetiredContextBackendDoesNotLoad(t *testing.T) {
	for _, kind := range []string{"file", "git", "s3", "bowrain"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), RecipeFileName)
			recipe := "version: v1\nname: app\ncontext:\n  backend: " + kind + "\n"
			require.NoError(t, os.WriteFile(path, []byte(recipe), 0o644))

			_, err := Load(path)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "the "+kind+" backend is retired")
			assert.Contains(t, err.Error(), "Use local")
			assert.Contains(t, err.Error(), "or server")
			assert.Contains(t, err.Error(), "kapi share --via server <server-url>")
		})
	}
}
