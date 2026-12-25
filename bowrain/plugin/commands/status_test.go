package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// statusProject writes a project with one unpushed JSON file, connected to
// serverURL, and returns its root.
func statusProject(t *testing.T, serverURL string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	_, err = project.InitProject(t.Context(), root, &project.Recipe{
		Version:     coreproj.CurrentVersion,
		Name:        "Status",
		Defaults:    coreproj.Defaults{SourceLanguage: "en"},
		Collections: []coreproj.Collection{{Path: "*.json"}},
		Server:      &project.ServerSpec{URL: serverURL + "/acme/proj-1", Stream: "main"},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "en.json"), []byte(`{"hello":"Hello"}`), 0o644))
	return root
}

func serverStatus(t *testing.T, root string) serverStatusJSON {
	t.Helper()
	out, err := runPluginCommand(t, "server-status", "--json", "-p", root)
	require.NoError(t, err, out)
	var got serverStatusJSON
	require.NoError(t, json.Unmarshal([]byte(out), &got), out)
	return got
}

// A server that cannot be reached leaves the push count standing, measured on
// this machine as `kapi ls` measures it, and says why the pull count is
// missing. It used to report 0 to push and 0 to pull.
func TestServerStatus_SaysWhenTheServerWasNotReached(t *testing.T) {
	isolateKapi(t)
	t.Setenv("KAPI_NO_PROJECT", "")
	automationApp(t)
	t.Setenv("KAPI_SERVER_CONFIG_DIR", t.TempDir())
	t.Setenv("KAPI_SERVER_PROJECT_URL", "")

	t.Run("a connection that fails", func(t *testing.T) {
		gone := httptest.NewServer(http.NotFoundHandler())
		url := gone.URL
		gone.Close()
		t.Setenv("KAPI_SERVER_TOKEN", "test-token")
		t.Setenv("KAPI_SERVER_URL", url)

		got := serverStatus(t, statusProject(t, url))
		assert.Equal(t, 1, got.PendingPush)
		assert.Zero(t, got.PendingPull)
		assert.Contains(t, got.Unreached, "connection refused")
	})

	t.Run("a connector the recipe cannot build", func(t *testing.T) {
		t.Setenv("KAPI_SERVER_TOKEN", "test-token")
		t.Setenv("KAPI_SERVER_URL", "http://127.0.0.1:2")

		got := serverStatus(t, statusProject(t, "http://127.0.0.1:1"))
		assert.Equal(t, 1, got.PendingPush)
		assert.Contains(t, got.Unreached, "auth token is for http://127.0.0.1:2")
	})

	t.Run("a server too old for the ref is reached", func(t *testing.T) {
		old := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(old.Close)
		t.Setenv("KAPI_SERVER_TOKEN", "test-token")
		t.Setenv("KAPI_SERVER_URL", old.URL)

		got := serverStatus(t, statusProject(t, old.URL))
		assert.Equal(t, 1, got.PendingPush)
		assert.Empty(t, got.Unreached)
	})
}

// kapi status asks the server about a push that is not known to have landed.
// Without a connection it says that it could not ask, and counts what the push
// sent as still to be pushed.
func TestServerStatus_AsksWhatBecameOfAPush(t *testing.T) {
	isolateKapi(t)
	t.Setenv("KAPI_NO_PROJECT", "")
	automationApp(t)
	t.Setenv("KAPI_SERVER_CONFIG_DIR", t.TempDir())
	t.Setenv("KAPI_SERVER_PROJECT_URL", "")
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")

	answer := map[string]any{"push_id": "p1", "status": "failed", "total": 1, "failed": 1, "reason": "another push changed kapi.yaml"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sync/main/status") {
			http.NotFound(w, r)
			return
		}
		assert.Equal(t, "p1", r.URL.Query().Get("push_id"))
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	open := func(t *testing.T, url string) string {
		t.Helper()
		t.Setenv("KAPI_SERVER_URL", url)
		root := statusProject(t, url)
		layout, err := coreproj.LayoutFor(root)
		require.NoError(t, err)
		require.NoError(t, project.UpdateSyncCache(t.Context(), layout, func(c *project.SyncCache) {
			c.OpenPush = &project.OpenPush{ID: "p1", SentAt: time.Date(2026, 12, 25, 4, 26, 12, 0, time.UTC)}
		}))
		return root
	}

	root := open(t, srv.URL)
	for range 2 {
		got := serverStatus(t, root)
		assert.Equal(t, 1, got.PendingPush)
		assert.Equal(t, &connector.OpenPush{ID: "p1", State: "failed", SentAt: "2026-12-25T04:26:12Z", Reason: "another push changed kapi.yaml"},
			got.Push, "the reason stays until the next push")
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	url := gone.URL
	gone.Close()
	got := serverStatus(t, open(t, url))
	assert.Equal(t, 1, got.PendingPush)
	assert.Equal(t, &connector.OpenPush{ID: "p1", State: "unknown", SentAt: "2026-12-25T04:26:12Z"}, got.Push)
	assert.NotEmpty(t, got.Unreached)
}
