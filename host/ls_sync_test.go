package host

import (
	"bytes"
	"context"
	"testing"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/output"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A connected project that no installed plugin serves lists its files without
// the sync standing, and says why, naming the plugin to install.
func TestMergeServerLs_SaysWhyNoPluginServesTheProject(t *testing.T) {
	setKapiVersion(t, "1.5.0-rc9")
	recipe := undecodedServerRecipe(t)
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)

	a := &App{}
	cmd := NewEnvCommand(context.Background(), "ls")
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	out := &output.LsOutput{Files: []output.LsEntry{{Path: "en.json"}}}

	a.MergeServerLs(cmd, recipe, proj, out, nil)

	assert.False(t, out.HasSync)
	assert.Contains(t, stderr.String(), "no per-file sync standing")
	assert.Contains(t, stderr.String(), "is not installed")
	assert.Contains(t, stderr.String(), "kapi plugin install bowrain")

	stderr.Reset()
	a.Quiet = true
	a.MergeServerLs(cmd, recipe, proj, out, nil)
	assert.Empty(t, stderr.String(), "--quiet keeps the listing alone")
}

// A project with no server says nothing about sync standing.
func TestMergeServerLs_SilentForALocalProject(t *testing.T) {
	recipe := newVenueTestProject(t, false)
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)

	cmd := NewEnvCommand(context.Background(), "ls")
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	(&App{}).MergeServerLs(cmd, recipe, proj, &output.LsOutput{}, nil)
	assert.Empty(t, stderr.String())
}
