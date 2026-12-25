package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/neokapi/neokapi/core/plugin/proto/v1"
	coreproj "github.com/neokapi/neokapi/core/project"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// The routes that only read never write the recipe: a status, a listing, a
// dry-run push and a pull from a published bundle leave a recipe with no id:
// as it is and do not ask the server for the project's identity. A pull that
// reads from the server takes it.
func TestDaemonTakesTheServerIdentityOnlyOnRoutesThatExchange(t *testing.T) {
	daemonTestApp(t)
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	t.Setenv("KAPI_SERVER_PROJECT_URL", "")
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	const key = "prj_restprojectkeyaaaaaaaaaaaa"
	var lookups atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/harbour/rest01" {
			lookups.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "rest01", "context_key": key})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAPI_SERVER_URL", srv.URL)

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	_, err = bproject.InitProject(t.Context(), root, &bproject.Recipe{
		Version:  coreproj.CurrentVersion,
		Name:     "site",
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
		Server:   &bproject.ServerSpec{URL: srv.URL + "/harbour/rest01"},
	})
	require.NoError(t, err)
	recipeID := func() string {
		p, err := bproject.Load(root)
		require.NoError(t, err)
		return p.Recipe.ID
	}

	d := newDaemonService(nil)
	project := &pb.ProjectRef{Root: root}
	_, _ = d.Status(t.Context(), &pb.StatusRequest{Project: project})
	_, _ = d.ListFiles(t.Context(), &pb.ListFilesRequest{Project: project})
	_, _ = d.Push(t.Context(), &pb.PushRequest{Project: project, DryRun: true})
	_, _ = d.Pull(t.Context(), &pb.PullRequest{Project: project, Bundle: filepath.Join(root, "no-bundle.json")})
	assert.Zero(t, lookups.Load(), "a route that only reads does not ask the server for the project")
	assert.Empty(t, recipeID(), "and does not write the recipe")

	_, _ = d.Pull(t.Context(), &pb.PullRequest{Project: project})
	assert.Equal(t, key, recipeID(), "a pull from the server takes the project's identity")
}

// A push of a project with a redaction rule is answered with the refusal
// alone, before the server is asked for anything.
func TestDaemonRefusesToPushARedactedProject(t *testing.T) {
	daemonTestApp(t)
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	t.Setenv("KAPI_SERVER_PROJECT_URL", "")
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAPI_SERVER_URL", srv.URL)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	_, err = bproject.InitProject(t.Context(), root, &bproject.Recipe{
		Version:  coreproj.CurrentVersion,
		Name:     "site",
		Defaults: coreproj.Defaults{SourceLanguage: "en", Redaction: &coreproj.RedactionSpec{Enabled: true, Rules: "no-such-file.yaml"}},
		Server:   &bproject.ServerSpec{URL: srv.URL + "/harbour/rest01"},
	})
	require.NoError(t, err)

	d := newDaemonService(nil)
	for _, req := range []*pb.PushRequest{{}, {DryRun: true}, {Force: true}, {Preview: true, Stream: "try"}} {
		req.Project = &pb.ProjectRef{Root: root}
		_, err := answerAlone(t.Context(), req, nil, func(ctx context.Context, _ any) (any, error) { return d.Push(ctx, req) })
		require.Error(t, err)
		st, ok := status.FromError(err)
		require.True(t, ok)
		assert.Equal(t, codes.FailedPrecondition, st.Code(), "kapi prints the message alone")
		assert.Contains(t, st.Message(), "defaults.redaction")
	}
	assert.Zero(t, asked.Load(), "the server received a request")
}
