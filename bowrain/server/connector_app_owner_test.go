package server

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/forge"
)

// An `auth: app` forge connector acts with the App's authority on the
// repository it names, so the connectors API accepts one only for a
// repository whose installation the calling workspace has claimed. Another
// workspace's repository, and one the App is not installed on, both answer
// 404, before any connector exists.
func TestRequireAppRepoOwner(t *testing.T) {
	s, _ := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	app, err := forge.NewGitHubApp("1", string(pemBytes), "app-secret")
	require.NoError(t, err)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/site/installation":
			_, _ = w.Write([]byte(`{"id": 42}`))
		case "/repos/rival/app/installation":
			_, _ = w.Write([]byte(`{"id": 99}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message": "Not Found"}`))
		}
	}))
	t.Cleanup(gh.Close)
	require.NoError(t, app.SetAPIBase(gh.URL))
	app.SetWebHost("github.com")
	s.GitHubApp = app
	_, err = s.ForgeInstallationStore.Claim(t.Context(), 42, "ws1")
	require.NoError(t, err)
	_, err = s.ForgeInstallationStore.Claim(t.Context(), 99, "ws2")
	require.NoError(t, err)

	check := func(connType string, config map[string]string) (int, error) {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/connectors", nil), rec)
		c.Set("workspace_id", "ws1")
		c.Set("workspace_role", platauth.RoleOwner)
		return rec.Code, s.requireAppRepoOwner(c, "ws1", connType, config)
	}

	_, err = check("forge", map[string]string{"auth": "app", "repo": "https://github.com/acme/site.git"})
	require.NoError(t, err, "the workspace's own installation")

	for name, repo := range map[string]string{
		"another workspace's installation": "https://github.com/rival/app.git",
		"a repository the App is not on":   "https://github.com/nobody/here.git",
	} {
		code, err := check("forge", map[string]string{"auth": "app", "repo": repo})
		require.ErrorIs(t, err, errAccessDenied, name)
		assert.Equal(t, http.StatusNotFound, code, name)
	}

	// The token is minted for the parsed path and the clone goes to the URL's
	// host, so a URL whose host or path could be read two ways is refused
	// before any installation is looked up.
	for name, repo := range map[string]string{
		"another host":           "https://evil.example/acme/site.git",
		"host lookalike":         "https://github.com.evil.example/acme/site.git",
		"credentials in the url": "https://x:y@github.com/acme/site.git",
		"a port":                 "https://github.com:8443/acme/site.git",
		"extra path segment":     "https://github.com/acme/site/extra.git",
		"dot-dot segment":        "https://github.com/acme/../site.git",
		"percent-encoded slash":  "https://github.com/acme%2Fsite/x.git",
		"query":                  "https://github.com/acme/site.git?x=1",
		"fragment":               "https://github.com/acme/site.git#x",
		"plain http":             "http://github.com/acme/site.git",
	} {
		code, err := check("forge", map[string]string{"auth": "app", "repo": repo})
		require.ErrorIs(t, err, errAccessDenied, name)
		assert.Equal(t, http.StatusBadRequest, code, name)
	}

	_, err = check("forge", map[string]string{"token": "ghp_x", "repo": "https://github.com/rival/app.git"})
	require.NoError(t, err, "a token connector brings its own credential")
	_, err = check("git", map[string]string{"auth": "app", "repo": "https://github.com/rival/app.git"})
	require.NoError(t, err, "only forge connectors use the App")
}
