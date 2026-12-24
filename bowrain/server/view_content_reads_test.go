package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
)

// Every route that returns a block's text, its translations, or a diff of
// them asks for view_content. A member who holds every other permission and
// has view_content denied reads none of it: a route about one thing refuses
// them, and the list of jobs, which holds the projects a caller may view, is
// empty.
func TestContentReads_TakeViewContent(t *testing.T) {
	env := newConnectorEnv(t)
	srv, ctx := env.srv, t.Context()

	blk := model.NewBlock("v1", "Hello")
	blk.Translatable = true
	blk.SetTargetText("de", "Hallo")
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, env.pid, "main", "en.json", []*model.Block{blk}))
	stored, err := srv.ContentStore.(store.BlockWriteStore).ItemBlocks(ctx, env.pid, "main", "en.json", []string{"v1"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	bid := stored[0].Block.ID

	require.NotNil(t, srv.JobStore)
	check := jobs.NewProjectCheckJob(env.wsID, env.ws, env.pid, "main", env.userID(t, "owner"))
	require.NoError(t, srv.JobStore.CreateJob(ctx, check))
	job := check.ID
	wireContextScan(t, srv)
	draft := &jobs.ContextScanJob{
		ID: id.New(), WorkspaceID: env.wsID, WorkspaceSlug: env.ws,
		Status: jobs.ContextScanStatusQueued, Request: json.RawMessage(`{"paste_text":"Hallo"}`),
	}
	require.NoError(t, srv.ContextScanStore.CreateContextScanJob(ctx, draft))
	scan := draft.ID

	project := "/" + env.pid
	reads := []struct{ method, path, body string }{
		{http.MethodGet, project + "/blocks/main?item=en.json", ""},
		{http.MethodGet, project + "/items/main", ""},
		{http.MethodGet, project + "/blocks/main/" + bid, ""},
		{http.MethodGet, project + "/blocks/main/" + bid + "/history?locale=de", ""},
		{http.MethodGet, project + "/blocks/main/" + bid + "/html?locale=de", ""},
		{http.MethodGet, project + "/blocks/main/" + bid + "/notes", ""},
		{http.MethodGet, project + "/blocks/main/" + bid + "/term-matches?locale=de", ""},
		{http.MethodGet, project + "/blocks/main/" + bid + "/tm-matches?locale=de", ""},
		{http.MethodGet, project + "/blocks/main/" + bid + "/fix-candidates?locale=de", ""},
		{http.MethodGet, project + "/collab/main?locale=de&file=en.json", ""},
		{http.MethodGet, project + "/preview/main?item=en.json&locale=de", ""},
		{http.MethodGet, project + "/review-deck/main/pages?locale=de", ""},
		{http.MethodGet, project + "/streams/main/diff", ""},
		{http.MethodPost, "/projects/" + env.pid + "/streams/main/changes/propose", `{"schema":"kapi.change/v1","ops":[]}`},
		{http.MethodPost, project + "/conflicts/none/decide", `{"answer":"server","shown":"r"}`},
		{http.MethodGet, "/connectors/shared/content", ""},
		{http.MethodGet, "/jobs", ""},
		{http.MethodGet, "/jobs/" + job, ""},
		{http.MethodGet, "/context-scans/" + scan, ""},
	}
	send := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/"+env.ws+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+env.jwts["owner"])
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec
	}

	for _, r := range reads {
		rec := send(r.method, r.path, r.body)
		assert.NotEqual(t, http.StatusForbidden, rec.Code, "%s %s is open to the owner: %s", r.method, r.path, rec.Body.String())
		if r.path == "/jobs" {
			assert.Contains(t, rec.Body.String(), job, "the owner's list holds the job")
		}
	}

	require.NoError(t, srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: env.wsID, SubjectType: platauth.DenySubjectUser, SubjectID: env.userID(t, "owner"),
		DeniedPerms: platauth.PermViewContent,
	}, nil))
	for _, r := range reads {
		rec := send(r.method, r.path, r.body)
		want := http.StatusForbidden
		switch r.path {
		case "/jobs/" + job: // named by its own id, so it does not exist for them
			want = http.StatusNotFound
		case "/jobs":
			want = http.StatusOK
			assert.JSONEq(t, `[]`, rec.Body.String(), "no job of a project they may not view")
		}
		assert.Equal(t, want, rec.Code, "%s %s: %s", r.method, r.path, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "Hallo", "%s %s", r.method, r.path)
	}
}
