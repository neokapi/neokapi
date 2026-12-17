package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The estimate asks about the stream a run started from the same client
// converges, so `kapi up` on a branch prices the branch's work rather than
// main's.
func TestEstimateConvergence_NamesTheClientsStream(t *testing.T) {
	var path, stream string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, stream = r.URL.Path, r.URL.Query().Get("stream")
		_, _ = w.Write([]byte(`{"source":{},"locales":[],"totals":{}}`))
	}))
	defer srv.Close()

	c := NewProjectBearerClient(srv.URL, "proj1", "tok")
	_, err := c.EstimateConvergence(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "/api/v1/projects/proj1/convergence/estimate", path)
	assert.Equal(t, "main", stream, "a client with no stream estimates main")

	c.SetStream("fix/thing")
	_, err = c.EstimateConvergence(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "fix/thing", stream)
}
