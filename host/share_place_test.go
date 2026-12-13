package host

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/pluginhost"
)

// standInBowrain installs a plugin named bowrain whose connect handler runs
// script, standing in for the kapi-bowrain binary.
func standInBowrain(t *testing.T, app *App, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in plugin is a shell script")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "kapi-bowrain")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\n"+script+"\n"), 0o755))
	m := &manifest.Manifest{
		ManifestVersion: manifest.CurrentVersion,
		Plugin:          bowrainPlugin,
		Version:         "0.0.1",
		Binary:          "kapi-bowrain",
		Capabilities:    manifest.Capabilities{Commands: []manifest.Command{{Name: "push"}}},
	}
	require.NoError(t, m.Validate())
	app.PluginHost = pluginhost.NewHost([]*pluginhost.Plugin{{
		Dir: dir, BinaryPath: bin, Manifest: m, Source: pluginhost.Source{Order: 1, Label: "test", Path: dir},
	}}, nil)
	t.Cleanup(func() { app.PluginHost = nil })
}

// TestShare_ViaBowrain: with the plugin, --via bowrain runs its connect
// handler on the recipe it writes; a connect that fails takes away the recipe
// the share wrote, and the folder is left as it was.
func TestShare_ViaBowrain(t *testing.T) {
	app, _ := contextOpsApp(t)

	t.Run("the connect fails", func(t *testing.T) {
		standInBowrain(t, app, "exit 3")
		root := contentFolder(t)
		_, err := app.Share(t.Context(), ShareRequest{Project: recipeOf(root), Via: ShareViaBowrain, Location: "https://bowrain.example"})
		require.Error(t, err)
		assert.NoFileExists(t, recipeOf(root))
		assert.NoDirExists(t, filepath.Join(root, project.StateDirName))
	})

	t.Run("the connect writes its block", func(t *testing.T) {
		standInBowrainRemote(t)
		standInBowrain(t, app, `printf 'bowrain:\n  url: %s\n' "$4" >> kapi.yaml`)
		root := contentFolder(t)
		res, err := app.Share(t.Context(), ShareRequest{Project: recipeOf(root), Via: ShareViaBowrain, Location: "https://bowrain.example/acme/site"})
		require.NoError(t, err)
		assert.True(t, res.BowrainPlugin)
		assert.Equal(t, []ShareFile{{Path: "kapi.yaml", Action: ShareFileCreated}}, res.Files)
		assert.Equal(t, ShareRungBowrain, res.Rung)
		assert.Equal(t, "https://bowrain.example/acme/site", res.Server)
	})

	t.Run("no server", func(t *testing.T) {
		standInBowrain(t, app, "exit 0")
		root := contentFolder(t)
		_, err := app.Share(t.Context(), ShareRequest{Project: recipeOf(root), Via: ShareViaBowrain})
		require.ErrorContains(t, err, "kapi share --via bowrain <server-url>")
		assert.Equal(t, ExitUsage, ExitCode(nil, err))
		assert.NoFileExists(t, recipeOf(root))
	})
}
