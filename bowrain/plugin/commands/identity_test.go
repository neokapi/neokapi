package commands

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/venue/project"
)

// serverRecipe writes a recipe connected to project pid in workspace ws on
// serverURL, with id as its id: (none when empty), and returns its directory.
func serverRecipe(t *testing.T, serverURL, ws, pid, id string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	recipe := &project.Recipe{
		Version:  coreproj.CurrentVersion,
		Name:     "site",
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
		Server:   &project.ServerSpec{URL: project.FormatProjectURL(serverURL, ws, pid)},
	}
	recipe.ID = id
	_, err = project.InitProject(t.Context(), root, recipe)
	require.NoError(t, err)
	return root
}

// A project created in the web app or over the API records its context under
// a key the server minted. A checkout whose recipe has no id: takes that key
// before it opens its stores, so its first push reads the server's log rather
// than failing on an operation of another project.
func TestAdoptServerIdentity_TakesTheServerProjectsKey(t *testing.T) {
	isolateKapi(t)
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	const key = "prj_restprojectkeyaaaaaaaaaaaa"
	srv := webProjectVenue(t, "harbour", "rest01", key)
	t.Setenv("KAPI_SERVER_URL", srv.URL)
	root := serverRecipe(t, srv.URL, "harbour", "rest01", "")

	var out bytes.Buffer
	require.NoError(t, AdoptServerIdentity(t.Context(), &out, root))

	adopted, err := project.Load(root)
	require.NoError(t, err)
	assert.Equal(t, key, adopted.Recipe.ID)
	assert.Contains(t, out.String(), "Wrote id: "+key)

	// The recipe now answers to the key, so a second call changes nothing.
	out.Reset()
	require.NoError(t, AdoptServerIdentity(t.Context(), &out, root))
	assert.Empty(t, out.String())
}

// A recipe that carries an id: keeps it, and the server is not asked: a
// checkout never takes a second identity behind its owner's back.
func TestAdoptServerIdentity_LeavesARecipeWithAnID(t *testing.T) {
	isolateKapi(t)
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		http.NotFound(w, nil)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAPI_SERVER_URL", srv.URL)
	own := coreproj.NewID()
	root := serverRecipe(t, srv.URL, "harbour", "rest01", own)

	var out bytes.Buffer
	require.NoError(t, AdoptServerIdentity(t.Context(), &out, root))

	kept, err := project.Load(root)
	require.NoError(t, err)
	assert.Equal(t, own, kept.Recipe.ID)
	assert.Empty(t, out.String())
	assert.Zero(t, asked.Load(), "a recipe with an id needs no lookup")
}

// The reason a push gives for a context it could not read keeps the id: to
// set when the server's log belongs to another key, since no later exchange
// can read that log. Other advice stays out of the one-line reason.
func TestContextReason_KeepsTheKeyToSet(t *testing.T) {
	decode := &workspace.ForeignProjectError{Line: 1, Segment: "prj_5b5nvofgjh7c7ppjqf3m3bsvla", Project: "site"}
	foreign := fmt.Errorf("workspace: read log/x.jsonl: %w\nSet `id: prj_5b5nvofgjh7c7ppjqf3m3bsvla` in kapi.yaml and run the command again", decode)
	assert.Contains(t, contextReason(foreign), "Set `id: prj_5b5nvofgjh7c7ppjqf3m3bsvla` in kapi.yaml")

	unreachable := fmt.Errorf("%w: dial tcp: refused\nNothing changed here at the pull", workspace.ErrRemoteUnreachable)
	assert.Equal(t, "dial tcp: refused", contextReason(unreachable))
	assert.Equal(t, "plain", contextReason(errors.New("plain")))
}
