package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The server archives a stream on DELETE /projects/:id/streams/:stream
// (bowrain/server/server.go). A client that asks anywhere else gets the
// router's 404, and `kapi stream archive` fails on every stream.
func TestArchiveStream_UsesTheServersRoute(t *testing.T) {
	var method, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := NewProjectBearerClient(srv.URL, "proj1", "tok")
	require.NoError(t, c.ArchiveStream(context.Background(), "feature/one"))

	assert.Equal(t, http.MethodDelete, method)
	assert.Equal(t, "/api/v1/projects/proj1/streams/feature/one", path)
}
