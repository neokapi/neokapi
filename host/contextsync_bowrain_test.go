package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
)

// writeRecipe writes kapi.yaml with body into a fresh folder.
func writeRecipe(t *testing.T, body string) string {
	t.Helper()
	recipe := filepath.Join(t.TempDir(), project.RecipeFileName)
	require.NoError(t, os.WriteFile(recipe, []byte(body), 0o600))
	return recipe
}

// A server backend names no location of its own: it shares the context with
// the project the recipe's server: block connects to, and the opener reads
// that project and stream from the resolved spec.
func TestResolveContextBackend_ServerReadsTheServerBlock(t *testing.T) {
	recipe := writeRecipe(t, `version: v1
source_language: en
server:
  url: https://bowrain.example/acme/p123
  stream: v2
`)
	info, err := ResolveContextBackend(recipe)
	require.NoError(t, err)
	assert.Equal(t, project.ContextBackendVenue, info.Kind)
	require.NotNil(t, info.spec.Venue, "the opener reads the project from the resolved spec")
	assert.Equal(t, project.ContextVenue{URL: "https://bowrain.example/acme/p123", Stream: "v2"}, *info.spec.Venue)
}

// A server: block with no url connects the project to nothing, so the
// context stays on this machine.
func TestResolveContextBackend_AServerBlockWithNoURLKeepsTheContextHere(t *testing.T) {
	info, err := ResolveContextBackend(writeRecipe(t, "version: v1\nsource_language: en\nserver:\n  converge: manual\n"))
	require.NoError(t, err)
	assert.Equal(t, project.ContextBackendLocal, info.Kind)
}

// A pull or a push through a server backend names Bowrain and the project,
// never the backend kind.
func TestDescribeRemote_NamesBowrainForTheProduct(t *testing.T) {
	assert.Equal(t, "Bowrain (https://bowrain.example/acme/p123)",
		describeRemote(workspace.RemoteDescriptor{Kind: "bowrain", Location: "https://bowrain.example/acme/p123", Governed: true}))
	assert.Equal(t, "folder the page's folder", describeRemote(workspace.RemoteDescriptor{Kind: "folder", Location: "the page's folder"}))
}
