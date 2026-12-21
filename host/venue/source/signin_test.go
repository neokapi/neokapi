package source

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/host"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// A recipe names the server, so the sign-in goes to it only when the
// sign-in names that server too. The connector and the knowledge client
// refuse before any request when it names another, and a CI token without
// KAPI_SERVER_URL names the hosted server.
func TestASignInGoesOnlyToTheServerItNames(t *testing.T) {
	for _, tc := range []struct {
		name     string
		signedIn func(srv string) string
		wantSent bool
	}{
		{"the recipe's server", func(srv string) string { return srv }, true},
		{"another server", func(string) string { return "https://elsewhere.example" }, false},
		{"no server, which is the hosted one", func(string) string { return "" }, false},
	} {
		for _, path := range []string{"/acme/proj123", "/projects/proj123"} {
			t.Run(tc.name+" "+path, func(t *testing.T) {
				t.Setenv("KAPI_SERVER_CONFIG_DIR", t.TempDir())
				var hits atomic.Int64
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					hits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"id":"proj123","name":"p"}`))
				}))
				defer srv.Close()
				t.Setenv("KAPI_SERVER_TOKEN", "signed-in-token")
				t.Setenv("KAPI_SERVER_URL", tc.signedIn(srv.URL))

				proj, reg := newServerProject(t, &bproject.ServerSpec{URL: srv.URL + path, Stream: "main"}, nil)
				conn, err := NewSourceConnector(t.Context(), &host.App{}, proj, reg)
				if !tc.wantSent {
					require.Error(t, err)
					assert.Contains(t, err.Error(), "KAPI_SERVER_URL")
					if path == "/acme/proj123" {
						_, kerr := NewKnowledgeClient(proj)
						require.Error(t, kerr)
						require.NotErrorIs(t, kerr, ErrNotWorkspaceClaimed)
					}
					assert.Zero(t, hits.Load(), "a request reached a server the sign-in does not name")
					return
				}
				require.NoError(t, err)
				defer conn.Close()
				_, err = conn.client.GetProjectMetadata(t.Context())
				require.NoError(t, err)
				if path == "/acme/proj123" {
					_, err = NewKnowledgeClient(proj)
					require.NoError(t, err)
				}
				assert.NotZero(t, hits.Load())
			})
		}
	}
}
