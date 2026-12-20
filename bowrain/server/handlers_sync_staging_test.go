package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// proxyChunk uploads a chunk through the server, as a client without direct
// uploads does.
func proxyChunk(t *testing.T, e http.Handler, projectID, token string, data []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut,
		"/api/v1/projects/"+projectID+"/sync/main/push/chunks/u1/0", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// commitChunk commits a push that names one chunk by its hash.
func commitChunk(t *testing.T, e http.Handler, projectID, token, hash string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"upload_id": "u1",
		"chunks": []map[string]any{{
			"index": 0, "content_type": "blocks", "hash": hash, "record_count": 1, "byte_size": 10,
		}},
		"items": json.RawMessage(`[{"name":"en.json","format":"json"}]`),
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/projects/"+projectID+"/sync/main/push/commit", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

// A chunk another workspace uploaded is neither reported as held nor accepted
// by a commit: each workspace's push sees only the chunks it uploaded.
func TestSyncPushChunks_StayInTheirWorkspace(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	farToken := addWorkspaceWithOwner(t, srv, "ws-far", "far", "user-far", "far@example.com")
	require.NoError(t, srv.ContentStore.CreateProject(t.Context(), &platstore.Project{
		ID: "p-far", Name: "Far", WorkspaceID: "ws-far", DefaultSourceLanguage: "en",
	}))
	e := srv.GetEcho()

	data := []byte("a chunk the other workspace pushed")
	hash := hashOf(data)
	proxyChunk(t, e, "p-far", farToken, data)

	out, rec := requestUploadsWith(t, e, pid, "Bearer "+token, map[string]any{"hashes": []string{hash}})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, out["have"], "another workspace's chunk is not held for this one")

	rec = commitChunk(t, e, pid, token, hash)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "not found in storage")

	out, rec = requestUploadsWith(t, e, "p-far", "Bearer "+farToken, map[string]any{"hashes": []string{hash}})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []any{hash}, out["have"], "the workspace that uploaded it holds it")
	rec = commitChunk(t, e, "p-far", farToken, hash)
	assert.NotContains(t, rec.Body.String(), "not found in storage")
}

// A chunk a workspace uploaded is held for every project of that workspace,
// and a commit there finds it.
func TestSyncPushChunks_AreHeldForTheWorkspaceThatUploadedThem(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	e := srv.GetEcho()

	data := []byte("a chunk this workspace pushed")
	hash := hashOf(data)
	proxyChunk(t, e, pid, token, data)

	out, rec := requestUploadsWith(t, e, pid, "Bearer "+token, map[string]any{"hashes": []string{hash}})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []any{hash}, out["have"])
	rec = commitChunk(t, e, pid, token, hash)
	assert.NotContains(t, rec.Body.String(), "not found in storage")
}
