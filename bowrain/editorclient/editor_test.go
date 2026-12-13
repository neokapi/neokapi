package editorclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// editorRecord captures one request the editor client made so tests can assert
// route, method, query, auth, and body.
type editorRecord struct {
	method string
	path   string
	query  string
	auth   string
	body   []byte
}

// editorServer routes by exact "METHOD PATH" to a canned (status, jsonBody)
// reply and records the last request. It returns a bare editor client.
func editorServer(t *testing.T, routes map[string]struct {
	status int
	body   string
}) (*EditorClient, *editorRecord) {
	t.Helper()
	got := &editorRecord{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method = r.Method
		got.path = r.URL.Path
		got.query = r.URL.RawQuery
		got.auth = r.Header.Get("Authorization")
		got.body, _ = io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		reply, ok := routes[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no route ` + key + `"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(reply.status)
		if reply.body != "" {
			_, _ = w.Write([]byte(reply.body))
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "tok"), got
}

type route = struct {
	status int
	body   string
}

func TestEditorListWorkspaces(t *testing.T) {
	c, got := editorServer(t, map[string]route{
		"GET /api/v1/workspaces": {200, `[{"id":"w1","name":"Acme","slug":"acme","description":"d","logo_url":"u","role":"owner"}]`},
	})
	ws, err := c.ListWorkspaces(context.Background())
	require.NoError(t, err)
	require.Len(t, ws, 1)
	assert.Equal(t, "acme", ws[0].Slug)
	assert.Equal(t, "owner", ws[0].Role)
	assert.Equal(t, "Bearer tok", got.auth)
}
