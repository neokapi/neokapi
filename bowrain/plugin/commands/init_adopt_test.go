package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreproj "github.com/neokapi/neokapi/core/project"
	// The plugin binary registers the bowrain context backend (plugin.go); the
	// pull after an adoption reads the project's log through it.
	_ "github.com/neokapi/neokapi/host/venue/contextbackend"
	"github.com/neokapi/neokapi/host/venue/project"
)

// webProjectVenue answers as a venue holding one project made in the web: a
// workspace, the project with its context key, and a log that holds nothing
// yet.
func webProjectVenue(t *testing.T, ws, pid, key string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/workspaces":
			_ = json.NewEncoder(w).Encode([]map[string]string{{"slug": ws, "name": ws}})
		case "/api/v1/" + ws + "/" + pid:
			_ = json.NewEncoder(w).Encode(map[string]string{"id": pid, "context_key": key})
		case "/api/v1/" + ws + "/" + pid + "/context/objects":
			_ = json.NewEncoder(w).Encode(map[string][]string{"names": {}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// `kapi init --server … --project <id>` against a project made in the web:
// the recipe `kapi init` scaffolded a moment before takes the project's
// context key as its id, in place of the one it was minted with, so the
// checkout never holds a second identity for the project.
func TestInitConnectAdoptsTheProjectsIdentity(t *testing.T) {
	isolateKapi(t)
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	t.Setenv("BOWRAIN_AUTH_TOKEN", "test-token")
	const key = "prj_webprojectkeyaaaaaaaaaaaaaa"
	srv := webProjectVenue(t, "harbour", "web01", key)
	t.Setenv("BOWRAIN_SERVER_URL", srv.URL)

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	recipe := &project.Recipe{
		Version:  coreproj.CurrentVersion,
		Name:     "Docs",
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
	}
	recipe.ID = coreproj.NewID()
	_, err = project.InitProject(t.Context(), root, recipe)
	require.NoError(t, err)

	require.NoError(t, runInitConnectCommand(t, root, "--server", srv.URL, "--project", "web01"))

	connected, err := project.Load(root)
	require.NoError(t, err)
	assert.Equal(t, key, connected.Recipe.ID, "the recipe takes the project's identity")
	assert.Equal(t, srv.URL+"/harbour/web01", connected.Recipe.Server.URL,
		"the recipe points at the project in the workspace that holds it")
}
