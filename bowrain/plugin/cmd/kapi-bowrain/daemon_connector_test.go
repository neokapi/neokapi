package main

import (
	"os/exec"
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

// The daemon runs in the directory the first invocation started it from and
// serves projects in other checkouts. Each project's stream is its own
// checkout's branch.
func TestDaemonTakesTheStreamFromTheProjectsCheckout(t *testing.T) {
	daemonTestApp(t)
	for _, key := range []string{"BOWRAIN_STREAM", "BOWRAIN_PROJECT_URL", "GITHUB_ACTIONS", "GITLAB_CI", "CIRCLECI", "TF_BUILD", "JENKINS_URL", "TRAVIS", "BUILDKITE"} {
		t.Setenv(key, "")
	}
	t.Setenv("BOWRAIN_AUTH_TOKEN", "test-token")
	t.Setenv("BOWRAIN_SERVER_URL", "http://127.0.0.1:1")

	elsewhere := t.TempDir()
	gitCheckout(t, elsewhere, "daemon-started-here")
	t.Chdir(elsewhere)

	root := t.TempDir()
	_, err := bproject.InitProject(t.Context(), root, &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
		Server:   &bproject.ServerSpec{URL: "http://127.0.0.1:1/ws/prj_test"},
	})
	require.NoError(t, err)
	gitCheckout(t, root, "feature-x")

	d := newDaemonService(nil)
	entry, err := d.projectFor(t.Context(), root)
	require.NoError(t, err)
	require.NoError(t, entry.connErr)
	assert.Equal(t, "feature-x", entry.connector.Stream())
}

// gitCheckout makes dir a git checkout with one commit on branch.
func gitCheckout(t *testing.T, dir, branch string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q", "--initial-branch=" + branch},
		{"add", "-A"},
		{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "first"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoErrorf(t, err, "git %v: %s", args, out)
	}
}
