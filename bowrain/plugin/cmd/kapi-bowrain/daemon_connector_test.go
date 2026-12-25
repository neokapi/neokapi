package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	pb "github.com/neokapi/neokapi/core/plugin/proto/v1"
	coreproj "github.com/neokapi/neokapi/core/project"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A recipe that names a server, with an auth token issued for another one:
// the connector cannot be built, and a push says why. An answer that the
// project is not connected to a server would send the user to the recipe,
// which is right as it is.
func TestDaemonPushReportsWhyTheConnectorCouldNotBeBuilt(t *testing.T) {
	daemonTestApp(t)
	t.Setenv("KAPI_SERVER_PROJECT_URL", "")
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	t.Setenv("KAPI_SERVER_URL", "http://127.0.0.1:2")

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
	assert.Contains(t, err.Error(), "no server configuration in kapi.yaml")
}

// The daemon runs in the directory the first invocation started it from and
// serves projects in other checkouts. Each project's stream is its own
// checkout's branch.
func TestDaemonTakesTheStreamFromTheProjectsCheckout(t *testing.T) {
	daemonTestApp(t)
	for _, key := range []string{"KAPI_STREAM", "KAPI_SERVER_PROJECT_URL", "GITHUB_ACTIONS", "GITLAB_CI", "CIRCLECI", "TF_BUILD", "JENKINS_URL", "TRAVIS", "BUILDKITE"} {
		t.Setenv(key, "")
	}
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	t.Setenv("KAPI_SERVER_URL", "http://127.0.0.1:1")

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
	assert.Equal(t, "feature-x", requestStream(t, d, root, ""))
}

// The daemon outlives a branch switch in the checkout it serves. The next
// request acts on the branch the checkout is on now, not the one it was on
// when the daemon loaded the project.
func TestDaemonFollowsTheCheckoutAcrossABranchSwitch(t *testing.T) {
	root := streamTestProject(t)
	gitCheckout(t, root, "feature-x")

	d := newDaemonService(nil)
	assert.Equal(t, "feature-x", requestStream(t, d, root, ""))

	git(t, root, "checkout", "-q", "-b", "feature-y")
	assert.Equal(t, "feature-y", requestStream(t, d, root, ""), "the request after the switch acts on the new branch")

	git(t, root, "checkout", "-q", "feature-x")
	assert.Equal(t, "feature-x", requestStream(t, d, root, ""), "and back")
}

// --stream names the stream of one request, and the next request without it
// goes back to the checkout's.
func TestDaemonTakesTheStreamARequestNames(t *testing.T) {
	root := streamTestProject(t)
	gitCheckout(t, root, "feature-x")

	d := newDaemonService(nil)
	assert.Equal(t, "release", requestStream(t, d, root, "release"))
	assert.Equal(t, "feature-x", requestStream(t, d, root, ""))
}

// A detached HEAD names no branch. A request that names its stream is served;
// one that does not is refused with the reason, and status lists it.
func TestDaemonServesANamedStreamOnADetachedHEAD(t *testing.T) {
	root := streamTestProject(t)
	gitCheckout(t, root, "feature-x")
	git(t, root, "checkout", "-q", "--detach")

	d := newDaemonService(nil)
	assert.Equal(t, "release", requestStream(t, d, root, "release"))

	_, err := d.Push(t.Context(), &pb.PushRequest{Project: &pb.ProjectRef{Root: root}})
	require.ErrorIs(t, err, bproject.ErrDetachedHEAD)

	st, err := d.Status(t.Context(), &pb.StatusRequest{Project: &pb.ProjectRef{Root: root}})
	require.NoError(t, err)
	assert.Contains(t, st.GetErrors(), bproject.ErrDetachedHEAD.Error())
}

// streamTestProject is a project whose recipe names a server, in an
// environment that names no stream and no CI.
func streamTestProject(t *testing.T) string {
	t.Helper()
	daemonTestApp(t)
	for _, key := range []string{"KAPI_STREAM", "KAPI_SERVER_PROJECT_URL", "GITHUB_ACTIONS", "GITLAB_CI", "CIRCLECI", "TF_BUILD", "JENKINS_URL", "TRAVIS", "BUILDKITE"} {
		t.Setenv(key, "")
	}
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	t.Setenv("KAPI_SERVER_URL", "http://127.0.0.1:1")
	root := t.TempDir()
	_, err := bproject.InitProject(t.Context(), root, &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
		Server:   &bproject.ServerSpec{URL: "http://127.0.0.1:1/ws/prj_test"},
	})
	require.NoError(t, err)
	return root
}

// requestStream is the stream one request to the daemon acts on, given the
// stream it names.
func requestStream(t *testing.T, d *daemonService, root, stream string) string {
	t.Helper()
	req, release, err := d.acquire(t.Context(), root, stream)
	require.NoError(t, err)
	defer release()
	conn, err := req.serverConnector()
	require.NoError(t, err)
	assert.Equal(t, conn.Stream(), conn.Client().Stream(), "the client sends the stream the connector keeps its refs under")
	return conn.Stream()
}

// git runs git in dir.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %v: %s", args, out)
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

// A recipe whose server block has its earlier key: the push and the pull say
// so, where asking for a server block would hide the one it has.
func TestDaemonRefusesTheEarlierServerKey(t *testing.T) {
	daemonTestApp(t)
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, coreproj.RecipeFileName),
		[]byte("version: v1\nbowrain:\n  url: http://127.0.0.1:1/ws/prj_test\n"), 0o600))

	d := newDaemonService(nil)
	project := &pb.ProjectRef{Root: root}
	const cause = "bowrain: is no longer a key of kapi.yaml. Use server"

	_, err := d.Push(t.Context(), &pb.PushRequest{Project: project})
	require.ErrorContains(t, err, cause)
	_, err = d.Pull(t.Context(), &pb.PullRequest{Project: project})
	require.ErrorContains(t, err, cause)
}
