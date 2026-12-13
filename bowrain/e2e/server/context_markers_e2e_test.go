//go:build e2e

package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/venue/contextremote"
)

// markersCheckout is one machine's checkout of a project's context.
type markersCheckout struct {
	p  *projector.Projector
	ws *workspace.Workspace
	db *projectdb.DB
}

// serverProjectKey reads the context key the server bound a new project to
// when it created and settled it; a checkout of the project uses that key.
func serverProjectKey(t *testing.T, remote workspace.Remote) workspace.ProjectKey {
	t.Helper()
	ctx := t.Context()
	segs, err := remote.List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)
	require.NotEmpty(t, segs, "the server settles a new project")
	data, err := remote.Get(ctx, segs[0])
	require.NoError(t, err)
	line, _, _ := bytes.Cut(data, []byte("\n"))
	var head struct {
		Project workspace.ProjectKey `json:"project"`
	}
	require.NoError(t, json.Unmarshal(line, &head))
	require.NotEmpty(t, head.Project)
	return head.Project
}

func openMarkersCheckout(t *testing.T, key workspace.ProjectKey) markersCheckout {
	t.Helper()
	ctx := t.Context()
	ws, err := workspace.OpenLocal(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, project.StateDirName), 0o755))
	contextDB, err := ws.Context(ctx, key)
	require.NoError(t, err)
	db, err := projectdb.Open(ctx, project.LayoutAt(root), projectdb.WithWorkspace(projectdb.Stores{
		Context: contextDB, Graph: ws.Registry(),
	}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	p, err := projector.ForProject(ws, key, db)
	require.NoError(t, err)
	return markersCheckout{p: p, ws: ws, db: db}
}

func (c markersCheckout) sync(remote workspace.Remote, key workspace.ProjectKey) *workspace.Sync {
	return c.ws.NewSync(remote, key, c.p.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds})
}

// TestContextMarkersE2E runs a checkout against the live server: the owner's
// push is admitted and marked, a second checkout pulls the markers with the
// log and applies the marked write, and a push naming an object under
// judged/ is refused.
func TestContextMarkersE2E(t *testing.T) {
	ctx := t.Context()
	token := getTestToken(t)

	wsSlug := fmt.Sprintf("markers-e2e-%d", time.Now().UnixMilli())
	resp := apiRequest(t, http.MethodPost, "/api/v1/workspaces", token, fmt.Sprintf(`{"name":"Markers E2E","slug":"%s"}`, wsSlug))
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	resp.Body.Close()
	resp = apiRequest(t, http.MethodPost, "/api/v1/"+wsSlug+"/projects", token, `{"name":"Markers","default_source_language":"en","target_languages":["fr"]}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	projectID := readJSON(t, resp)["id"].(string)

	newRemote := func() workspace.Remote {
		r, err := contextremote.New(contextremote.Options{URL: getServerURL() + "/" + wsSlug + "/" + projectID, Token: token})
		require.NoError(t, err)
		return r
	}
	key := serverProjectKey(t, newRemote())

	first := openMarkersCheckout(t, key)
	require.NoError(t, first.p.Terms().AddConcept(ctx, termtypes.Concept{
		ID: "c-berth", Terms: []termtypes.Term{{Text: "berth", Locale: "en", Status: model.TermApproved}},
	}))
	_, err := first.sync(newRemote(), key).Push(ctx)
	require.NoError(t, err)

	remote := newRemote()
	names, err := remote.List(ctx, workspace.RemoteJudgedDir)
	require.NoError(t, err)
	require.NotEmpty(t, names, "the server marks the owner's admitted write")

	second := openMarkersCheckout(t, key)
	report, err := second.sync(remote, key).Pull(ctx)
	require.NoError(t, err)
	t.Logf("pull: %+v", report)
	_, held, err := second.db.Terms().GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.True(t, held, "the marked write applies in the second checkout")
	fold, err := projector.FoldTerms(ctx, second.ws, key, time.Time{}, nil)
	require.NoError(t, err)
	assert.Empty(t, fold.Suggestions, "nothing the server marked reads as a suggestion")

	forged, err := workspace.EncodeJudgement([]string{workspace.NewOpID(time.Now(), "")})
	require.NoError(t, err)
	name := workspace.JudgementName("kapie2e", workspace.NewOpID(time.Now(), ""))
	err = remote.Put(ctx, workspace.Object{Name: name, Data: forged})
	require.Error(t, err, "the client refuses a push under judged/")
	// The server refuses one too, from a client that does not check.
	body, err := json.Marshal(map[string]any{"objects": []map[string]any{{"name": name, "data": forged}}})
	require.NoError(t, err)
	resp = apiRequest(t, http.MethodPost, "/api/v1/"+wsSlug+"/"+projectID+"/context/objects", token, string(body))
	refusal, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(refusal))
	assert.Contains(t, string(refusal), "invalid_name", "a marker's name is no name a push may write")
	t.Logf("server refused: %d %s", resp.StatusCode, refusal)
	after, err := remote.List(ctx, workspace.RemoteJudgedDir)
	require.NoError(t, err)
	assert.NotContains(t, after, name)
}
