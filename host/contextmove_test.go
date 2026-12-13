package host

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// standInBowrainRemote registers a bowrain backend that keeps the context in
// a folder, standing in for the server, and returns the folder.
func standInBowrainRemote(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	RegisterContextRemote(project.ContextBackendBowrain, func(context.Context, project.ContextBackend) (workspace.Remote, error) {
		return workspace.NewFileRemote(dir), nil
	})
	t.Cleanup(func() {
		remoteOpenersMu.Lock()
		delete(remoteOpeners, project.ContextBackendBowrain)
		remoteOpenersMu.Unlock()
	})
	return dir
}

// A recipe connected to Bowrain with no context: block keeps its context on
// Bowrain.
func TestResolveContextBackend_ABowrainProjectKeepsItsContextThere(t *testing.T) {
	recipe := writeRecipe(t, `version: v1
source_language: en
bowrain:
  url: https://bowrain.example/acme/p123
`)
	info, err := ResolveContextBackend(recipe)
	require.NoError(t, err)
	assert.Equal(t, project.ContextBackendBowrain, info.Kind)
	assert.Equal(t, "venue", info.From)
	assert.Equal(t, "https://bowrain.example/acme/p123", info.Location)

	var b bytes.Buffer
	require.NoError(t, info.FormatText(&b))
	assert.Equal(t, "Context: Managed on Bowrain (https://bowrain.example/acme/p123), where the recipe connects the project.\n", b.String())
}

// A recipe connected to Bowrain that keeps its context anywhere else is
// refused with the command that moves it.
func TestResolveContextBackend_ASplitContextIsRefused(t *testing.T) {
	for _, tt := range []struct {
		name, block, where string
	}{
		{name: "this machine", block: "context:\n  backend: local\n", where: "this machine"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			recipe := writeRecipe(t, "version: v1\nsource_language: en\n"+tt.block+"bowrain:\n  url: https://bowrain.example/acme/p123\n")
			_, err := ResolveContextBackend(recipe)
			var split *ContextSplitError
			require.ErrorAs(t, err, &split)
			assert.Contains(t, err.Error(), "connects the project to Bowrain (https://bowrain.example/acme/p123)")
			assert.Contains(t, err.Error(), "keeps its context on "+tt.where+".")
			assert.Contains(t, err.Error(), "run `kapi share --via bowrain` to move it")
		})
	}
}

// Connecting a project whose context stays on this machine moves its context
// to Bowrain: the recipe names the bowrain backend, and the sync that follows
// pushes the context there.
func TestShare_ViaBowrainMovesTheContext(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "move-local")
	proposeUtilise(t, app, root, person)

	server := standInBowrainRemote(t)
	standInBowrain(t, app, `printf 'bowrain:\n  url: %s\n' "$4" >> kapi.yaml`)
	res, err := app.Share(t.Context(), ShareRequest{Project: recipeOf(root), Via: ShareViaBowrain, Location: "https://bowrain.example/acme/site"})
	require.NoError(t, err)

	require.NotNil(t, res.Moved)
	assert.Equal(t, ContextMove{From: project.ContextBackendLocal}, *res.Moved)
	assert.Equal(t, []ShareFile{{Path: "kapi.yaml", Action: ShareFileUpdated}}, res.Files)
	proj, err := project.Load(recipeOf(root))
	require.NoError(t, err)
	assert.Equal(t, project.ContextBackend{Backend: project.ContextBackendBowrain}, *proj.Context)
	assert.Equal(t, ShareRungBowrain, res.Rung)
	require.NotNil(t, res.Sync)
	assert.Equal(t, 1, res.Sync.Push.Pushed, "the change reaches Bowrain")
	logs, err := workspace.NewFileRemote(server).List(t.Context(), workspace.RemoteLogDir)
	require.NoError(t, err)
	assert.NotEmpty(t, logs)
	assert.Contains(t, shareText(t, res), "  context moved from this machine\n")
}

// A project already connected to Bowrain moves its context without naming
// the server again.
func TestShare_ViaBowrainMovesTheContextOfAConnectedProject(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "move-connected")
	recipe, err := os.ReadFile(recipeOf(root))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(recipeOf(root), append(recipe, []byte("context:\n  backend: local\nbowrain:\n  url: https://bowrain.example/acme/site\n")...), 0o600))
	proposeUtilise(t, app, root, person)

	standInBowrainRemote(t)
	standInBowrain(t, app, "exit 3") // the connect must not run
	res, err := app.Share(t.Context(), ShareRequest{Project: recipeOf(root), Via: ShareViaBowrain})
	require.NoError(t, err)
	assert.Equal(t, ContextMove{From: project.ContextBackendLocal}, *res.Moved)
	assert.Equal(t, 1, res.Sync.Push.Pushed)
	assert.Contains(t, shareText(t, res), "  context moved from this machine\n")
	info, err := ResolveContextBackend(recipeOf(root))
	require.NoError(t, err)
	assert.Equal(t, project.ContextBackendBowrain, info.Kind)
}

// A recipe that names a retired backend stops the move before anything is
// written, with the error that names the backends that replace it.
func TestShare_ViaBowrainStopsOnARetiredBackend(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "move-retired")
	recipe, err := os.ReadFile(recipeOf(root))
	require.NoError(t, err)
	before := append(bytes.Clone(recipe), []byte("context:\n  backend: git\n")...)
	require.NoError(t, os.WriteFile(recipeOf(root), before, 0o600))

	standInBowrainRemote(t)
	standInBowrain(t, app, `printf 'bowrain:\n  url: %s\n' "$4" >> kapi.yaml`)
	_, err = app.Share(t.Context(), ShareRequest{Project: recipeOf(root), Via: ShareViaBowrain, Location: "https://bowrain.example/acme/site"})
	require.ErrorContains(t, err, "the git backend is retired")
	after, err := os.ReadFile(recipeOf(root))
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}

// Bowrain is the one place --via names, and a project on Bowrain whose recipe
// keeps its context on this machine has the share's status name the split and
// its fix instead of failing.
func TestShare_ABowrainProjectRefusesASecondPlace(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "split")
	recipe, err := os.ReadFile(recipeOf(root))
	require.NoError(t, err)
	connected := append(bytes.Clone(recipe), []byte("bowrain:\n  url: https://bowrain.example/acme/site\n")...)
	require.NoError(t, os.WriteFile(recipeOf(root), connected, 0o600))

	_, err = app.Share(t.Context(), ShareRequest{Project: recipeOf(root), Via: "folder", Location: t.TempDir()})
	require.ErrorContains(t, err, `--via "folder" is not a place to share through; use bowrain <server-url>`)
	assert.Equal(t, ExitUsage, ExitCode(nil, err))
	after, err := os.ReadFile(recipeOf(root))
	require.NoError(t, err)
	assert.Equal(t, string(connected), string(after))

	require.NoError(t, os.WriteFile(recipeOf(root), append(connected, []byte("context:\n  backend: local\n")...), 0o600))
	res, err := app.Share(t.Context(), ShareRequest{Project: recipeOf(root), Status: true})
	require.NoError(t, err)
	assert.Equal(t, ShareRungBowrain, res.Rung)
	assert.Contains(t, res.Problem, "run `kapi share --via bowrain` to move it")
	rung, err := RecipeRung(recipeOf(root))
	require.NoError(t, err)
	assert.Equal(t, ShareRungBowrain, rung)
}
