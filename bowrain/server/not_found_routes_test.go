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
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// A route asked about something that does not exist answers 404 with a generic
// "<what> not found". The store's own wording, SQL text included, stays out of
// the body. Each row names a resource that is missing, in a project that exists
// and in one that does not.
func TestRoutes_AMissingResourceIsNotFound(t *testing.T) {
	srv, token := newTestServer(t)
	ctx := t.Context()
	require.NoError(t, srv.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "nf-proj", Name: "Not found", WorkspaceID: "test-ws", DefaultSourceLanguage: "en",
	}))
	require.NoError(t, srv.AuthStore.CreateRoleTemplate(ctx, &platauth.RoleTemplate{
		ID: "nf-role", WorkspaceID: "test-ws", Name: "readers", Permissions: platauth.PermViewContent,
	}))

	for _, tc := range []struct {
		method, path, body, want string
	}{
		// The project does not exist.
		{http.MethodGet, "/api/v1/test/no-such-project", "", "project not found"},
		{http.MethodDelete, "/api/v1/test/no-such-project", "", "project not found"},
		{http.MethodDelete, "/api/v1/test/no-such-project/permanent", "", "project not found"},
		{http.MethodGet, "/api/v1/test/no-such-project/review-deck/main?locale=fr", "", "project not found"},
		{http.MethodGet, "/api/v1/test/no-such-project/review-deck/main/collections?locale=fr", "", "project not found"},
		{http.MethodGet, "/api/v1/test/no-such-project/pending-review/main", "", "project not found"},
		{http.MethodGet, "/api/v1/test/no-such-project/preview/main?item=a.json", "", "project not found"},
		{http.MethodGet, "/api/v1/test/no-such-project/blocks/main", "", "project not found"},
		{http.MethodPost, "/api/v1/test/no-such-project/actions/main/pseudo-translate", `{"item":"a.json","target_locale":"fr"}`, "project not found"},
		// The project exists; what it names does not.
		{http.MethodGet, "/api/v1/test/nf-proj/blocks/main/b-missing", "", "block not found"},
		{http.MethodGet, "/api/v1/test/nf-proj/blocks/main/b-missing/notes", "", "block not found"},
		{http.MethodGet, "/api/v1/test/nf-proj/blocks/main/b-missing/review-context?target_locale=fr", "", "block not found"},
		{http.MethodPut, "/api/v1/test/nf-proj/blocks/main/b-missing/access", `{"access":"restricted"}`, "block not found"},
		{http.MethodPost, "/api/v1/test/nf-proj/actions/main/qa-check-block", `{"block_id":"b-missing","locale":"fr"}`, "block not found"},
		{http.MethodGet, "/api/v1/test/nf-proj/items/main/one?item=missing.json", "", "item not found"},
		{http.MethodDelete, "/api/v1/test/nf-proj/items/main?name=missing.json", "", "item not found"},
		{http.MethodGet, "/api/v1/test/nf-proj/assets/main/a-missing", "", "asset not found"},
		{http.MethodGet, "/api/v1/test/nf-proj/collections/main/c-missing", "", "collection not found"},
		{http.MethodPut, "/api/v1/test/nf-proj/collections/main/c-missing", `{}`, "collection not found"},
		{http.MethodPost, "/api/v1/test/nf-proj/streams/s-missing/lock", "", "stream not found"},
		{http.MethodPost, "/api/v1/test/nf-proj/streams/s-missing/unlock", "", "stream not found"},
		{http.MethodDelete, "/api/v1/test/nf-proj/tags/t-missing", "", "tag not found"},
		{http.MethodPut, "/api/v1/test/nf-proj/members/u-missing", `{"role_id":"nf-role"}`, "project member not found"},
		{http.MethodDelete, "/api/v1/test/nf-proj/members/u-missing", "", "project member not found"},
		// Workspace records that do not exist.
		{http.MethodDelete, "/api/v1/test/groups/g-missing", "", "group not found"},
		{http.MethodDelete, "/api/v1/test/deny-rules/r-missing", "", "deny rule not found"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.GetEcho().ServeHTTP(rec, req)
			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
			var got ErrorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got), rec.Body.String())
			assert.Equal(t, tc.want, got.Error)
		})
	}
}

// Locking a stream another lock holds is a conflict, said in the server's words.
func TestLockStream_AlreadyLockedIsAConflict(t *testing.T) {
	srv, token := newTestServer(t)
	ctx := t.Context()
	require.NoError(t, srv.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "lock-proj", Name: "Lock", WorkspaceID: "test-ws", DefaultSourceLanguage: "en",
	}))
	branches, ok := srv.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok, "the test server's store makes streams")
	require.NoError(t, branches.CreateStream(ctx, &platstore.Stream{ProjectID: "lock-proj", Name: "feature", Parent: "main"}))

	lock := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/test/lock-proj/streams/feature/lock", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec
	}
	require.Equal(t, http.StatusOK, lock().Code)
	rec := lock()
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"error":"stream is already locked"}`, rec.Body.String())
}
