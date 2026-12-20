package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// A recipe that still carries a `context:` block fails to load, whatever the
// block names, and the error says to remove it.
func TestRecipeWithAContextBlockDoesNotLoad(t *testing.T) {
	for _, block := range []string{"  backend: server\n", "  backend: local\n", "  backend: git\n  path: /srv/team\n"} {
		t.Run(block, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), RecipeFileName)
			recipe := "version: v1\nname: app\ncontext:\n" + block
			require.NoError(t, os.WriteFile(path, []byte(recipe), 0o644))

			_, err := Load(path)
			require.ErrorIs(t, err, ErrContextBlock)
			assert.Contains(t, err.Error(), "Remove the context: block; the server: block decides")
		})
	}
}

// contextBlock is a `context:` block as a recipe written before it was
// retired carries it.
func contextBlock(t *testing.T) yaml.Node {
	t.Helper()
	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte("backend: server\n"), &doc))
	return *doc.Content[0]
}
