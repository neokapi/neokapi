package client

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sent is one request a test server got.
type sent struct{ path, auth, signed, body string }

// answering is a server that sends statuses in turn, and 204 after the last. It
// records each request.
func answering(t *testing.T, statuses ...int) (*httptest.Server, *[]sent) {
	t.Helper()
	var got []sent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/refresh" {
			_, _ = io.WriteString(w, `{"access_token":"new","refresh_token":"next"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		got = append(got, sent{r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-Signed"), string(body)})
		status := http.StatusNoContent
		if len(got) <= len(statuses) {
			status = statuses[len(got)-1]
		}
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "1")
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

// The credential goes to the server's own address and to no other.
func TestUploadBlob_SignsInOnlyOnItsOwnServer(t *testing.T) {
	const path = "/api/v1/ws/p/sync/main/blobs/k"
	own, ownGot := answering(t)
	other, otherGot := answering(t)
	c := NewWorkspaceClient(own.URL, "ws", "p", "tok")
	signed := map[string]string{"X-Signed": "1"}

	require.NoError(t, c.UploadBlob(t.Context(), path, nil, []byte("picture"), "image/png"))
	require.NoError(t, c.UploadBlob(t.Context(), own.URL+path, nil, []byte("picture"), "image/png"))
	require.NoError(t, c.UploadBlob(t.Context(), other.URL+path, signed, []byte("picture"), "image/png"))

	want := sent{path: path, auth: "Bearer tok", body: "picture"}
	assert.Equal(t, []sent{want, want}, *ownGot)
	assert.Equal(t, []sent{{path: path, signed: "1", body: "picture"}}, *otherGot)
}

// An upload is sent whole again after the server's limit of files a minute, and
// after a new access token.
func TestUploadBlob_IsSentAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		auth   string
	}{
		"after the limit":         {http.StatusTooManyRequests, "Bearer tok"},
		"with a new access token": {http.StatusUnauthorized, "Bearer new"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, got := answering(t, tc.status)
			c := NewWorkspaceClient(srv.URL, "ws", "p", "tok")
			c.SetRefreshToken("refresh", nil)

			require.NoError(t, c.UploadBlob(t.Context(), "/blob", nil, []byte("picture"), "image/png"))

			assert.Equal(t, []sent{{"/blob", "Bearer tok", "", "picture"}, {"/blob", tc.auth, "", "picture"}}, *got)
		})
	}
}

func TestUploadBlob_ReportsARefusal(t *testing.T) {
	srv, got := answering(t, http.StatusRequestEntityTooLarge)
	err := NewWorkspaceClient(srv.URL, "ws", "p", "tok").UploadBlob(t.Context(), "/blob", nil, []byte("picture"), "image/png")
	var status *StatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, http.StatusRequestEntityTooLarge, status.StatusCode)
	assert.Len(t, *got, 1)
}

// A large body has the time it needs at a slow connection's speed.
func TestTransport_ALargeBodyHasMoreTime(t *testing.T) {
	c := NewTransport("http://server.example", "tok")
	limit := func(size int64) time.Duration {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, "http://server.example/blob", strings.NewReader("x"))
		require.NoError(t, err)
		req.ContentLength = size
		return c.clientFor(req).Timeout
	}
	assert.Equal(t, defaultClientTimeout, limit(2_000))
	assert.Equal(t, defaultClientTimeout+8*time.Second, limit(1_000_000))
	assert.Equal(t, defaultClientTimeout+8000*time.Second, limit(1_000_000_000))
	assert.Equal(t, defaultClientTimeout, c.httpClient.Timeout, "the limit of other requests stays")
}
