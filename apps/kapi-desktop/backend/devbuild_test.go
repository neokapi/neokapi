package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/core/devenvtest"
)

// A development build of the app opens nothing over a person's own workspace.
// The home screen gets the error, which it shows, and every way to open a
// project returns it.
func TestADevelopmentBuildOpensNothingInAPersonsWorkspace(t *testing.T) {
	folder := contentFolder(t, "harbour")
	root := devenvtest.PersonsWorkspace(t)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	t.Setenv("KAPI_HOME_DIR", home)
	app := newTestApp(t)

	_, err = app.ListWorkspaceProjects()
	require.ErrorIs(t, err, dataroot.ErrDevBuild)
	assert.Contains(t, err.Error(), dataroot.EnvAllowDevBuild+"=1")

	_, err = app.OpenProject(folder)
	require.ErrorIs(t, err, dataroot.ErrDevBuild)
	saved := filepath.Join(t.TempDir(), "kapi.yaml")
	_, err = app.NewProject("Harbour", "en", nil, saved)
	require.ErrorIs(t, err, dataroot.ErrDevBuild)
	assert.NoFileExists(t, saved)
	_, err = app.CreateSampleProject("kapimart")
	require.ErrorIs(t, err, dataroot.ErrDevBuild)
	assert.NoDirExists(t, filepath.Join(home, "KapiProjects"))

	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, entries, 1, "nothing is added to the data root")
	assert.Equal(t, dataroot.WorkspacesDirName, entries[0].Name())
}
