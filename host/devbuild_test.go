package host

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/project"
)

// filesUnder lists the files and folders under dir with their contents.
func filesUnder(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			out[p] = ""
			return err
		}
		data, err := os.ReadFile(p)
		out[p] = string(data)
		return err
	}))
	return out
}

func devBuildProject(t *testing.T) string {
	t.Helper()
	recipe := filepath.Join(t.TempDir(), project.RecipeFileName)
	require.NoError(t, os.WriteFile(recipe, []byte("version: v1\nname: Harbour\n"), 0o644))
	return recipe
}

// Every way into the workspace stops for a development build, and none of them
// writes in it.
func TestADevelopmentBuildStopsAtAPersonsWorkspace(t *testing.T) {
	recipe := devBuildProject(t)
	root := devenvtest.PersonsWorkspace(t)
	before := filesUnder(t, root)
	a := &App{}
	t.Cleanup(a.Shutdown)

	_, err := a.Workspace(t.Context())
	require.ErrorIs(t, err, dataroot.ErrDevBuild)
	_, err = a.ProjectDB(t.Context(), filepath.Dir(recipe))
	require.ErrorIs(t, err, dataroot.ErrDevBuild)
	require.ErrorIs(t, project.EnsureLayout(project.LayoutAt(filepath.Dir(recipe))), dataroot.ErrDevBuild)

	_, err = project.ResolveRecipePath(recipe)
	require.ErrorIs(t, err, dataroot.ErrDevBuild)
	_, err = a.ResolveMCPCallProject(WithMCPRoots(t.Context(), []string{filepath.Dir(recipe)}), recipe)
	require.ErrorIs(t, err, dataroot.ErrDevBuild)

	assert.Equal(t, before, filesUnder(t, root))
}

// kapi init writes no project manifest when it cannot store the project's
// state.
func TestADevelopmentBuildStopsBeforeInitWrites(t *testing.T) {
	devenvtest.PersonsWorkspace(t)
	dir := t.TempDir()
	_, err := InitProject(dir, InitOptions{Name: "harbour"})
	require.ErrorIs(t, err, dataroot.ErrDevBuild)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// A draft's state is under the data root too, in a folder of its own.
func TestADevelopmentBuildStopsAtADraft(t *testing.T) {
	root := devenvtest.PersonsWorkspace(t)
	before := filesUnder(t, root)
	dir := t.TempDir()
	a := &App{}
	t.Cleanup(a.Shutdown)
	require.NoError(t, a.BindDraftProject(dir, "draft-key", DraftStateDir(dir), []byte("version: v1\nname: Draft\n")))
	_, err := a.ProjectDB(t.Context(), dir)
	require.ErrorIs(t, err, dataroot.ErrDevBuild)
	assert.Equal(t, before, filesUnder(t, root))
}

// A plugin's process can be a published build that opens the workspace, so a
// development build of kapi stops before it starts one for a project.
func TestADevelopmentBuildStartsNoServerVerb(t *testing.T) {
	recipe := devBuildProject(t)
	ph, _ := stalePluginHost(t)
	ph.CommandRoute("push").Plugin.Manifest.Capabilities.SchemaExtensions[0].Name = "server"
	a := &App{PluginHost: ph}
	require.NoError(t, a.CheckServerPlugin(ph.CommandRoute("push"), []string{"-p", recipe}))

	devenvtest.PersonsWorkspace(t)
	require.ErrorIs(t, a.CheckServerPlugin(ph.CommandRoute("push"), []string{"-p", recipe}), dataroot.ErrDevBuild)
	require.NoError(t, a.CheckServerPlugin(ph.CommandRoute("push"), []string{"-p", recipe, "--help"}))
	require.NoError(t, a.CheckServerPlugin(ph.CommandRoute("auth"), []string{"-p", recipe}))
}
