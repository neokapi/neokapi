package main

import (
	"testing"

	pb "github.com/neokapi/neokapi/core/plugin/proto/v1"
	coreproj "github.com/neokapi/neokapi/core/project"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A recipe that names a server, with an auth token issued for another one:
// the connector cannot be built, and a push says why. The daemon used to fall
// back to a local-only connector and answer that the project was not
// connected to a server at all, which sent the user looking at the recipe.
func TestDaemonPushReportsWhyTheConnectorCouldNotBeBuilt(t *testing.T) {
	daemonTestApp(t)
	t.Setenv("BOWRAIN_PROJECT_URL", "")
	t.Setenv("BOWRAIN_AUTH_TOKEN", "test-token")
	t.Setenv("BOWRAIN_SERVER_URL", "http://127.0.0.1:2")

	root := t.TempDir()
	_, err := bproject.InitProject(t.Context(), root, &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
		Server:   &bproject.ServerSpec{URL: "http://127.0.0.1:1/ws/prj_test"},
	})
	require.NoError(t, err)

	d := newDaemonService(nil)
	project := &pb.ProjectRef{Root: root}
	const cause = "auth token is for http://127.0.0.1:2 but project points to http://127.0.0.1:1"

	_, err = d.Push(t.Context(), &pb.PushRequest{Project: project})
	require.Error(t, err)
	assert.Contains(t, err.Error(), cause, "the push names the cause")
	assert.NotContains(t, err.Error(), "not connected to a server")

	_, err = d.Pull(t.Context(), &pb.PullRequest{Project: project})
	require.Error(t, err)
	assert.Contains(t, err.Error(), cause, "so does a pull")

	// Routes that need no server still answer, and status carries the cause.
	_, err = d.ListFiles(t.Context(), &pb.ListFilesRequest{Project: project})
	require.NoError(t, err)
	st, err := d.Status(t.Context(), &pb.StatusRequest{Project: project})
	require.NoError(t, err)
	require.NotEmpty(t, st.GetErrors())
	assert.Contains(t, st.GetErrors()[len(st.GetErrors())-1], cause)
}

// A recipe with no server block: the push names the missing block.
func TestDaemonPushNamesAMissingServerBlock(t *testing.T) {
	daemonTestApp(t)
	root := daemonProjectRoot(t)

	d := newDaemonService(nil)
	_, err := d.Push(t.Context(), &pb.PushRequest{Project: &pb.ProjectRef{Root: root}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no server configuration in the kapi recipe")
}
