package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/venue/schema"
	"github.com/neokapi/neokapi/kapi-desktop/backend/sample"
	"gopkg.in/yaml.v3"
)

// openSharingProject opens a project of its own in an App on a workspace of
// its own, and returns the tab id and the recipe path.
func openSharingProject(t *testing.T, app *App, name string) (string, string) {
	t.Helper()
	_, recipe := scaffoldNamedProject(t, filepath.Join(t.TempDir(), name), project.NewID(), name)
	tab, err := app.OpenProject(recipe)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	return tab.ID, recipe
}

// TestProjectSharing_ReadsTheVenue: a recipe connected to a Bowrain server
// names its host beside the place the context is shared.
func TestProjectSharing_ReadsTheVenue(t *testing.T) {
	proj := &project.KapiProject{Extras: map[string]yaml.Node{
		schema.VenueKey: serverExtra(t, "url: https://app.bowrain.cloud/acme/help\n"),
	}}
	got := (&App{}).projectSharingAt(t.Context(), "", proj, "/ws")
	assert.Equal(t, project.ContextBackendLocal, got.Kind)
	assert.Equal(t, "app.bowrain.cloud", got.VenueHost)
	assert.Equal(t, "https://app.bowrain.cloud/acme/help", got.VenueURL)
}

// TestSyncProjectContext_RefusesAProjectWithNoPlace: a project whose context
// stays on this machine has nowhere to sync with, and the host's refusal comes
// back as it is.
func TestSyncProjectContext_RefusesAProjectWithNoPlace(t *testing.T) {
	app := newWorkspaceApp(t)
	tab, _ := openSharingProject(t, app, "Syncing")

	_, err := app.SyncProjectContext(tab)
	require.EqualError(t, err, "there is nowhere to sync with: the context stays on this machine. Connect the project to a Bowrain server to share it: `kapi share --via bowrain <server-url>`")
}

// TestShareView_NoPlaceStandsOnThisMac: a recipe that names no place, and a
// tab over the context alone, stand on the first rung with the workspace as
// the only place the context is kept.
func TestShareView_NoPlaceStandsOnThisMac(t *testing.T) {
	app := newWorkspaceApp(t)
	tab, _ := openSharingProject(t, app, "Local")
	location := workspaceRootOf(t, app)

	view, err := app.ShareView(tab)
	require.NoError(t, err)
	assert.Equal(t, host.ShareRungMachine, view.Rung)
	assert.Equal(t, &ProjectSharing{Kind: project.ContextBackendLocal, From: "default", Workspace: location}, view.Sharing)
	assert.Empty(t, view.Error)
	require.NotNil(t, view.Rules)
	assert.Zero(t, *view.Rules)

	home, err := app.ListWorkspaceProjects()
	require.NoError(t, err)
	require.Len(t, home.Projects, 1)
	ctxTab, err := app.OpenWorkspaceContext(home.Projects[0].Key)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(ctxTab.ID) })
	view, err = app.ShareView(ctxTab.ID)
	require.NoError(t, err)
	assert.Equal(t, host.ShareRungMachine, view.Rung)
	assert.Equal(t, &ProjectSharing{Kind: project.ContextBackendLocal, From: "default", Workspace: location}, view.Sharing)
	assert.Nil(t, view.Rules, "a tab with no checkout counts no rules")
	assert.False(t, view.BowrainPlugin, "nothing connects a project from a tab with no checkout")

	_, err = app.ShareView("no-such-tab")
	require.EqualError(t, err, `project tab "no-such-tab" not found`)
}

// TestShareView_ABrokenPlaceStandsOnThisMac: a `context:` block broken after
// the project opened leaves the page on the first rung with the recipe
// check's words, and so does a block that names a retired backend.
func TestShareView_ABrokenPlaceStandsOnThisMac(t *testing.T) {
	app := newWorkspaceApp(t)
	tab, recipe := openSharingProject(t, app, "Broken")
	data, err := os.ReadFile(recipe)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(recipe, append(data, []byte("context:\n  backend: dropbox\n")...), 0o644))

	view, err := app.ShareView(tab)
	require.NoError(t, err)
	assert.Equal(t, host.ShareRungMachine, view.Rung)
	assert.Equal(t, project.ContextBackendLocal, view.Sharing.Kind)
	assert.Contains(t, view.Error, `"dropbox" is not a backend`)

	require.NoError(t, os.WriteFile(recipe, append(data, []byte("context:\n  backend: git\n")...), 0o644))
	view, err = app.ShareView(tab)
	require.NoError(t, err)
	assert.Equal(t, host.ShareRungMachine, view.Rung)
	assert.Contains(t, view.Error, "the git backend is retired")
}

// TestShareView_KapiMartCountsTheMapsRules: the Share page's rule count is the
// number the Overview shows for the same project.
func TestShareView_KapiMartCountsTheMapsRules(t *testing.T) {
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	app := NewApp()
	t.Cleanup(func() { app.shutdownEngine() })
	dir := t.TempDir()
	require.NoError(t, sample.Scaffold("kapimart", dir))
	tab, err := app.OpenProject(filepath.Join(dir, project.RecipeFileName))
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	_, err = app.SyncProjectStore(tab.ID)
	require.NoError(t, err)

	summary, err := app.OverviewSummary(tab.ID)
	require.NoError(t, err)
	view, err := app.ShareView(tab.ID)
	require.NoError(t, err)
	require.NotNil(t, view.Rules)
	assert.Positive(t, summary.Rules)
	assert.Equal(t, summary.Rules, *view.Rules)
}

// TestShareView_ConnectedToBowrain: a recipe with a `bowrain:` block stands on
// the second rung and names the server it connects to.
func TestShareView_ConnectedToBowrain(t *testing.T) {
	app := newWorkspaceApp(t)
	tab, recipe := openSharingProject(t, app, "Bowrain")
	data, err := os.ReadFile(recipe)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(recipe, append(data, []byte(schema.VenueKey+":\n  url: https://app.bowrain.cloud/acme/help\n")...), 0o644))

	view, err := app.ShareView(tab)
	require.NoError(t, err)
	assert.Equal(t, host.ShareRungBowrain, view.Rung)
	assert.Equal(t, "https://app.bowrain.cloud/acme/help", view.Sharing.VenueURL)
	assert.Equal(t, "app.bowrain.cloud", view.Sharing.VenueHost)
}
