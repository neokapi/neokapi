package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// Restoring an archived project and restoring a stream to a past point are two
// routes, each reachable over HTTP and each behind its own permission.
func TestRestoreRoutes_EachHandlerAnswersItsOwnRoute(t *testing.T) {
	srv, owner := newTestServer(t)
	ctx := t.Context()
	require.NoError(t, srv.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "rp-proj", Name: "Restore", WorkspaceID: "test-ws", DefaultSourceLanguage: "en",
	}))
	viewer := &platauth.User{ID: "u-viewer", Email: "viewer@example.com", Name: "Viewer"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, viewer))
	require.NoError(t, srv.AuthStore.AddMember(ctx, "test-ws", viewer.ID, platauth.RoleViewer))
	viewerToken, err := platauth.GenerateToken(viewer, "test-secret", time.Hour)
	require.NoError(t, err)

	post := func(token, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec
	}

	t.Run("restore brings an archived project back", func(t *testing.T) {
		require.NoError(t, srv.ContentStore.ArchiveProject(ctx, "rp-proj"))
		assert.Equal(t, http.StatusForbidden, post(viewerToken, "/api/v1/test/rp-proj/restore", "").Code,
			"restoring a project needs manage-project permission")
		rec := post(owner, "/api/v1/test/rp-proj/restore", "")
		require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
		p, err := srv.ContentStore.GetProject(ctx, "rp-proj")
		require.NoError(t, err)
		assert.False(t, p.Archived, "the project is no longer archived")
	})

	t.Run("restore-to-point restores a stream", func(t *testing.T) {
		assert.Equal(t, http.StatusForbidden, post(viewerToken, "/api/v1/test/rp-proj/restore-to-point", `{"to_cursor":0}`).Code,
			"restoring to a point needs rollback permission")
		rec := post(owner, "/api/v1/test/rp-proj/restore-to-point", `{}`)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "to_version, to_cursor, or to_time")
		rec = post(owner, "/api/v1/test/rp-proj/restore-to-point", `{"to_time":"`+time.Now().UTC().Format(time.RFC3339)+`"}`)
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"restored"`)
	})
}
