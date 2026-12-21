package commands

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/host/venue/config"
)

// selfHostedServer answers /api/v1/auth/me and counts every request.
func selfHostedServer(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/api/v1/auth/me" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"u1","email":"ci@self.example","name":"CI"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// A CI token beside a configured self-hosted server.url is that server's:
// auth status asks it, and nothing else, who the token belongs to.
func TestAuthStatusAsksTheConfiguredServerForACIToken(t *testing.T) {
	isolateKapi(t)
	srv, hits := selfHostedServer(t)
	dir := t.TempDir()
	t.Setenv(config.ConfigDirEnvVar, dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, config.ConfigApp+".yaml"), []byte("server:\n  url: "+srv.URL+"\n"), 0o600))
	t.Setenv(config.TokenEnvVar, "ci-token")
	t.Setenv(config.ServerURLEnvVar, "")

	out, err := runPluginCommand(t, "auth", "status")
	require.NoError(t, err)
	assert.Contains(t, out, srv.URL)
	assert.NotContains(t, out, config.DefaultServerURL)
	assert.NotZero(t, hits.Load(), "the configured server is asked")
}

// A CI token beside a per-machine configuration that exists and cannot be
// parsed goes to no server: the file could name a self-hosted one.
func TestAuthStatusRefusesACITokenBesideAnUnreadableConfig(t *testing.T) {
	for _, env := range []string{"named", ""} {
		t.Run("KAPI_SERVER_URL="+env, func(t *testing.T) {
			isolateKapi(t)
			srv, hits := selfHostedServer(t)
			dir := t.TempDir()
			t.Setenv(config.ConfigDirEnvVar, dir)
			cfg := filepath.Join(dir, config.ConfigApp+".yaml")
			require.NoError(t, os.WriteFile(cfg, []byte("server:\n  url: [unclosed\n"), 0o600))
			t.Setenv(config.TokenEnvVar, "ci-token")
			if env != "" {
				env = srv.URL
			}
			t.Setenv(config.ServerURLEnvVar, env)

			out, err := runPluginCommand(t, "auth", "status")
			require.Error(t, err, out)
			assert.Contains(t, err.Error(), cfg, "the refusal names the file")
			assert.Zero(t, hits.Load(), "no request reached any server")
		})
	}
}

// kapi init against a server the sign-in was not made for is refused before
// any request, on both the --project path and the create path.
func TestInitRefusesASignInForAnotherServer(t *testing.T) {
	for _, project := range []string{"", "web01"} {
		t.Run("project="+project, func(t *testing.T) {
			isolateKapi(t)
			t.Setenv(config.ConfigDirEnvVar, t.TempDir())
			named, namedHits := selfHostedServer(t)
			signedIn, signedInHits := selfHostedServer(t)
			t.Setenv(config.TokenEnvVar, "ci-token")
			t.Setenv(config.ServerURLEnvVar, signedIn.URL)

			prevServer, prevProject := initServerURL, initProjectID
			t.Cleanup(func() { initServerURL, initProjectID = prevServer, prevProject })
			initServerURL, initProjectID = named.URL, project

			_, err := runInitNonInteractive(t.Context(), t.TempDir())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "authenticated with different server")
			assert.Zero(t, namedHits.Load(), "no request reached the server the init named")
			assert.Zero(t, signedInHits.Load())
		})
	}
}
