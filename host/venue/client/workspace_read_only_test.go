package client

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The error for a workspace that is read-only has the sentence of the server as its
// text. The request is sent once, also when requests are repeated.
func TestDo_AWorkspaceThatIsReadOnly(t *testing.T) {
	answer, sent := "", 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent++
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := NewWorkspaceClient(srv.URL, "fernwell", "p1", "token")
	ctx := WithRepeats(t.Context(), Repeats{First: time.Millisecond, Limit: time.Minute})

	const ended = "The trial of this workspace has ended. The owner can subscribe under Settings, Billing. You can still read and export everything."
	answer = `{"error":"` + ended + `","message":"` + ended + `","code":"workspace_read_only","reason":"trial_ended","reference":"r1"}`
	err := c.DoJSON(ctx, http.MethodPost, "/api/v1/fernwell/p1/runs", nil, nil, nil)
	var readOnly *WorkspaceReadOnlyError
	require.ErrorAs(t, err, &readOnly)
	assert.Equal(t, ended, readOnly.Error())
	assert.Equal(t, 1, sent)
	var refused *StatusError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, http.StatusForbidden, refused.StatusCode)
	assert.True(t, refused.Permanent())

	answer = `{"code":"workspace_read_only"}`
	err = c.DoJSON(ctx, http.MethodPost, "/api/v1/fernwell/p1/runs", nil, nil, nil)
	require.ErrorAs(t, err, &readOnly)
	assert.Equal(t, "this workspace is read-only", readOnly.Error())

	for _, other := range []string{`{"error":"insufficient permissions"}`, "no"} {
		answer = other
		err = c.DoJSON(ctx, http.MethodPost, "/api/v1/fernwell/p1/runs", nil, nil, nil)
		assert.NotErrorAs(t, err, &readOnly, other)
		require.ErrorAs(t, err, &refused, other)
		assert.Equal(t, other, refused.Body, "the body reaches the caller whole")
	}
}
