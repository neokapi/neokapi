package client

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A workspace that has given up the address in the recipe answers with the
// present one, and the error says which line to change to what.
func TestDo_AWorkspaceThatMoved(t *testing.T) {
	answer := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := NewWorkspaceClient(srv.URL, "fernwell", "p1", "token")

	answer = `{"error":"workspace_moved","message":"This workspace has moved.","address":"harbour"}`
	_, err := c.GetProjectMetadata(t.Context())
	var moved *WorkspaceMovedError
	require.ErrorAs(t, err, &moved)
	assert.Equal(t, "this workspace has a new address: change server.url in kapi.yaml to "+srv.URL+"/harbour/p1", moved.Error())
	var refused *StatusError
	require.ErrorAs(t, err, &refused, "it is still the refusal it came as")
	assert.Equal(t, http.StatusNotFound, refused.StatusCode)

	_, err = c.OverviewSummary(t.Context())
	require.ErrorAs(t, err, &moved, "a read that goes through DoJSON")
	assert.Equal(t, "harbour", moved.Address)

	for _, other := range []string{
		`{"error":"workspace not found"}`,
		`{"error":"workspace_moved"}`,
		`{"error":"workspace_moved","address":"\u001b[2Jharbour"}`,
		"not found",
	} {
		answer = other
		_, err = c.GetProjectMetadata(t.Context())
		assert.NotErrorAs(t, err, &moved, other)
		require.ErrorAs(t, err, &refused, other)
		assert.Equal(t, other, refused.Body, "the body reaches the caller whole")
	}
}
