package host

import (
	"bytes"
	"context"
	"testing"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// standInVenueRemote registers a server backend that keeps the context in
// a folder, standing in for the server, and returns the folder.
func standInVenueRemote(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	RegisterContextRemote(project.ContextBackendVenue, func(context.Context, project.ContextBackend) (workspace.Remote, error) {
		return workspace.NewFileRemote(dir), nil
	})
	t.Cleanup(func() {
		remoteOpenersMu.Lock()
		delete(remoteOpeners, project.ContextBackendVenue)
		remoteOpenersMu.Unlock()
	})
	return dir
}

// A recipe connected to a server keeps its context there.
func TestResolveContextBackend_AServerProjectKeepsItsContextThere(t *testing.T) {
	recipe := writeRecipe(t, `version: v1
source_language: en
server:
  url: https://bowrain.example/acme/p123
`)
	info, err := ResolveContextBackend(recipe)
	require.NoError(t, err)
	assert.Equal(t, project.ContextBackendVenue, info.Kind)
	assert.Equal(t, "venue", info.From)
	assert.Equal(t, "https://bowrain.example/acme/p123", info.Location)

	var b bytes.Buffer
	require.NoError(t, info.FormatText(&b))
	assert.Equal(t, "Context: connected to https://bowrain.example/acme/p123, where kapi.yaml connects the project.\n", b.String())
}

// A recipe with no server block keeps its context on this machine.
func TestResolveContextBackend_AProjectWithNoServerKeepsItsContextHere(t *testing.T) {
	info, err := ResolveContextBackend(writeRecipe(t, "version: v1\nsource_language: en\n"))
	require.NoError(t, err)
	assert.Equal(t, project.ContextBackendLocal, info.Kind)
	assert.Equal(t, "default", info.From)

	var b bytes.Buffer
	require.NoError(t, info.FormatText(&b))
	assert.Contains(t, b.String(), "on this machine only")
	assert.Contains(t, b.String(), "kapi init --server")
}

// A recipe that still carries a context: block is refused with the fix,
// whether or not it connects the project to a server.
func TestResolveContextBackend_AContextBlockIsRefused(t *testing.T) {
	for name, recipe := range map[string]string{
		"with a server":    "version: v1\nsource_language: en\ncontext:\n  backend: server\nserver:\n  url: https://bowrain.example/acme/p123\n",
		"without a server": "version: v1\nsource_language: en\ncontext:\n  backend: local\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ResolveContextBackend(writeRecipe(t, recipe))
			require.ErrorIs(t, err, project.ErrContextBlock)
			assert.Contains(t, err.Error(), "Remove the context: block")
		})
	}
}

// A recipe that connects the project under a retired key is refused in the
// words a load refuses it with, never answered as a project with no server.
func TestContextSync_ARetiredServerKeyIsRefused(t *testing.T) {
	recipe := writeRecipe(t, "version: v1\nbowrain:\n  url: https://bowrain.example/acme/p123\n")
	_, loadErr := project.Load(recipe)
	require.ErrorContains(t, loadErr, "bowrain: is no longer a key of kapi.yaml. Use server")

	_, err := ResolveContextBackend(recipe)
	require.EqualError(t, err, loadErr.Error())

	a := &App{}
	a.InitRegistries()
	t.Cleanup(a.Shutdown)
	_, err = a.ContextBackend(t.Context(), recipe)
	require.EqualError(t, err, loadErr.Error())
	for _, noPush := range []bool{false, true} {
		_, err = a.SyncProjectContext(t.Context(), ContextSyncRequest{Project: recipe, NoPush: noPush})
		require.EqualError(t, err, loadErr.Error())
	}
}
