package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
)

// The stream value retired content is held under names no stream, so a request
// that names it is refused wherever the name sits.
func TestAReservedStreamNameIsRefused(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	flat, scoped := "/api/v1/projects/"+pid, "/api/v1/test/"+pid
	escaped := url.PathEscape(store.StreamRetired)

	for _, tc := range []struct {
		name, method, target string
		body                 any
	}{
		{"the path of a push", http.MethodPost, flat + "/sync/" + store.StreamRetired + "/push/init", map[string]any{}},
		{"the path of a read", http.MethodGet, flat + "/sync/" + store.StreamRetired + "/ref", nil},
		{"an escaped path", http.MethodGet, flat + "/sync/%7Eretired/ref", nil},
		{"a query", http.MethodGet, scoped + "/convergence?stream=" + url.QueryEscape(store.StreamRetired), nil},
		{"a new stream", http.MethodPost, scoped + "/streams", map[string]any{"name": store.StreamRetired, "parent": "main"}},
		{"the parent of a new stream", http.MethodPost, scoped + "/streams", map[string]any{"name": "x", "parent": store.StreamRetired}},
		{"the stream of a tag", http.MethodPost, scoped + "/tags", map[string]any{"name": "v1", "stream": store.StreamRetired, "kind": "release"}},
		{"a merge", http.MethodPost, scoped + "/streams/" + escaped + "/merge", map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := serve(t, srv, tc.method, tc.target, token, tc.body)
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		})
	}

	rec := serve(t, srv, http.MethodGet, flat+"/sync/main/ref", token, nil)
	assert.Equal(t, http.StatusOK, rec.Code, "another name passes: %s", rec.Body.String())
}

// The status of a push carries what it retired, what came back, and what the
// recipe leaves out.
func TestPushStatusNamesRetiredAndReturnedFiles(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	require.NoError(t, srv.JobStore.CreateJob(t.Context(), &jobs.TranslationJob{
		ID: "p-retired", ProjectID: pid, PushID: "p-retired", ItemName: jobs.SyncPushItemName, Status: jobs.StatusQueued}))
	require.NoError(t, srv.JobStore.SetPushParts(t.Context(), "p-retired",
		`{"retired":["a.json"],"returned":["b.json"],"outside_recipe":{"count":1,"items":["c.docx"]}}`))

	rec := serve(t, srv, http.MethodGet, "/api/v1/projects/"+pid+"/sync/main/status?push_id=p-retired", token, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, []any{"a.json"}, got["retired"])
	assert.Equal(t, []any{"b.json"}, got["returned"])
	assert.Equal(t, map[string]any{"count": float64(1), "items": []any{"c.docx"}}, got["outside_recipe"])
}
