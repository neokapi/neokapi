package client

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A server that redirects a token-carrying request to another host sends that
// host nothing: the package's helpers follow no redirect off the server the
// request went to, so the token stays with it.
func TestProjectContextKeyFollowsNoRedirectOffTheServer(t *testing.T) {
	var reached, withAuth atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		if r.Header.Get("Authorization") != "" {
			withAuth.Add(1)
		}
		_, _ = w.Write([]byte(`{"context_key":"prj_otherhostkeyaaaaaaaaaaaaaa"}`))
	}))
	t.Cleanup(other.Close)
	// httptest serves on 127.0.0.1; naming the other server "localhost"
	// makes it another host on the same machine.
	otherURL := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherURL+r.URL.RequestURI(), http.StatusFound)
	}))
	t.Cleanup(server.Close)

	_, err := ProjectContextKey(t.Context(), server.URL, "secret-token", "harbour", "rest01")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refused a redirect")
	assert.Zero(t, reached.Load(), "the other host receives no request")
	assert.Zero(t, withAuth.Load(), "and no Authorization header")
}

// A redirect on the same server is followed.
func TestPinnedHTTPClientFollowsARedirectOnTheSameServer(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/new", http.StatusFound)
	})
	mux.HandleFunc("/new", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	resp, err := PinnedHTTPClient(0).Get(server.URL + "/old")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}
