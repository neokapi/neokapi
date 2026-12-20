package forge

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/safehttp/safehttptest"
)

// A forge host comes from a repository URL a workspace saved. The forge client
// reaches only public addresses, on any port: a repository URL that names a
// loopback or private address, or a name that resolves to one, is refused
// before anything is sent.
func TestForgeClient_RefusesPrivateRepositoryHosts(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("[]"))
	}))
	defer ts.Close()
	safehttptest.Serve(t, ts)

	for _, repoURL := range []string{
		"https://127.0.0.1/acme/site",
		"https://127.0.0.1:8443/acme/site",
		"https://10.0.0.5/acme/site",
		"https://10.0.0.5:8443/acme/site",
		"https://[::1]:8443/acme/site",
		"https://169.254.169.254/acme/site",
		"https://" + safehttptest.PrivateHost + "/acme/site",
		"https://" + safehttptest.PrivateHost + ":8443/acme/site",
	} {
		for _, kind := range []Kind{KindGitHub, KindGitLab} {
			t.Run(string(kind)+" "+repoURL, func(t *testing.T) {
				repo, err := ParseRepo(repoURL)
				require.NoError(t, err)
				_, err = NewClient(kind, "tok", nil).EnsureDeliveryPR(t.Context(), DeliveryRequest{
					Repo: repo, HeadBranch: "bowrain/translations", BaseBranch: "main", Title: "t",
				})
				require.Error(t, err)
				assert.Contains(t, err.Error(), "rejected", "refused by the address policy")
			})
		}
	}
	assert.Zero(t, hits.Load(), "nothing reached a server")
}

// A forge on a public host is reached on the port its repository URL names.
func TestForgeClient_ReachesAPublicHostOnItsPort(t *testing.T) {
	var paths []string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`[{"number": 3, "html_url": "https://example.com/acme/site/pull/3"}]`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer ts.Close()
	base := safehttptest.Serve(t, ts)
	require.True(t, strings.HasPrefix(base, "https://"+safehttptest.Host+":"))

	repo, err := ParseRepo(base + "/acme/site.git")
	require.NoError(t, err)
	pr, err := NewClient(KindGitHub, "tok", nil).EnsureDeliveryPR(t.Context(), DeliveryRequest{
		Repo: repo, HeadBranch: "bowrain/translations", BaseBranch: "main", Title: "t",
	})
	require.NoError(t, err)
	assert.Equal(t, 3, pr.Number)
	assert.Equal(t, []string{"GET /api/v3/repos/acme/site/pulls", "PATCH /api/v3/repos/acme/site/pulls/3"}, paths)
}
