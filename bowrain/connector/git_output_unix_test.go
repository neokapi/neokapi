//go:build unix

package connector

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/registry"
)

// What the installed git prints about a remote it cannot read keeps its
// reason, and loses everything of the address past its path.
func TestGitOutput_OfTheInstalledGit(t *testing.T) {
	requireGit(t)
	// The server asks for a login, so git gives up on the password it lacks.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")

	for name, tc := range map[string]struct{ remote, reason string }{
		"no password":         {"https://secret@" + host + "/acme/site.git", "could not read Password"},
		"a refused password":  {"https://user:secret@" + host + "/acme/site.git?token=secret", "Authentication failed"},
		"an encoded user":     {"https://se%63ret@" + host + "/acme/site.git", "could not read Password"},
		"a query with spaces": {"https://user:secret@" + host + "/acme/site.git?token=a secret", "fatal"},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := gitCommand(t.Context(), "-c", "http.sslVerify=false", "ls-remote", "--", tc.remote)
			cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "LC_ALL=C")
			out, err := cmd.CombinedOutput()
			require.Error(t, err)

			got := gitOutput(out, tc.remote)
			assert.Contains(t, got, tc.reason)
			assert.Contains(t, got, "https://"+host)
			assert.NotContains(t, got, "secret")
		})
	}
}

func TestGitOutput(t *testing.T) {
	const remote = "https://us'er:se'cret@example.com/acme/a site.git?token=a secret"
	for in, want := range map[string]string{
		"fatal: cannot read '" + remote + "'":                                           "fatal: cannot read 'https://example.com/acme/a%20site.git'",
		"fatal: 'https://example.com/acme/a site.git?token=a secret/' not found":        "fatal: 'https://example.com/acme/a%20site.git/' not found",
		"could not read Password for 'https://us'er@example.com'":                       "could not read Password for 'https://example.com'",
		"redirected to https://user:secret@other.example.com:8443/x?secret#secret now":  "redirected to https://other.example.com:8443/x now",
		"cannot use https://user:se%zzcret@example.com/x":                               "cannot use [address]",
		"fatal: couldn't find remote ref main\nhint: name <user>@<host> or a:b instead": "fatal: couldn't find remote ref main\nhint: name <user>@<host> or a:b instead",
	} {
		assert.Equal(t, want, gitOutput([]byte(in), remote), in)
	}
}

// fakeGit puts a git on the path that answers origin's address, and that fails
// the one subcommand named with a message that quotes its remote.
func fakeGit(t *testing.T, fails, remote string) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
case " $* " in
*" get-url "*) echo "$FAKE_REMOTE" ;;
*" $FAKE_FAILS "*) echo "fatal: unable to access '$FAKE_REMOTE/': refused"; exit 128 ;;
*" diff "*) exit 1 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_REMOTE", remote)
	t.Setenv("FAKE_FAILS", fails)
}

// Every command that contacts the remote says why it failed, and names the
// remote without its password and its query.
func TestGitConnectors_NameNoCredentialOfTheRemote(t *testing.T) {
	const remote = "https://user:secret@" + publicGitHost + "/acme/site.git?token=secret"
	fakeGitDNS(t)
	reg := registry.NewFormatRegistry()
	checkout := func(t *testing.T) string {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, ".git"), 0o755))
		return dir
	}
	list := func(c platconn.IntegrationConnector) error { _, err := c.List(t.Context()); return err }
	publish := func(c platconn.IntegrationConnector) error {
		return c.Publish(t.Context(), []*platconn.ContentItem{}, platconn.PublishOptions{})
	}
	git := func(t *testing.T, dir string) platconn.IntegrationConnector {
		c, err := NewGitConnector(reg, map[string]string{"repo": remote, "local_path": dir})
		require.NoError(t, err)
		return c
	}

	for name, tc := range map[string]struct {
		fails string
		run   func(t *testing.T) error
	}{
		"clone": {"clone", func(t *testing.T) error { return list(git(t, filepath.Join(t.TempDir(), "new"))) }},
		"pull":  {"pull", func(t *testing.T) error { return list(git(t, checkout(t))) }},
		"push":  {"push", func(t *testing.T) error { return publish(git(t, checkout(t))) }},
		"delivery push": {"push", func(t *testing.T) error {
			c, err := NewForgeConnector(reg, map[string]string{
				"repo": remote, "token": "t", "project_id": "p", WorkspaceConfigKey: "ws",
			})
			require.NoError(t, err)
			c.git.localPath = checkout(t)
			return publish(c)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			fakeGit(t, tc.fails, remote)
			err := tc.run(t)
			require.ErrorContains(t, err, "unable to access 'https://"+publicGitHost+"/acme/site.git/': refused")
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

// A connector that is refused, and the names a connector takes from its
// address, hold no part of a credential either.
func TestConnectorAddresses_StayOutOfRefusalsAndNames(t *testing.T) {
	reg := registry.NewFormatRegistry()
	for _, address := range []string{
		"-https://user:secret@example.com/acme/site.git",
		"https://user:secret@example.com/acme/site.git\n",
		"https://user:secret@example.com:secret/acme/site.git",
		"https://user:sec/ret-secret@example.com/acme/site.git",
		"http://user:secret@example.com/acme/site.git?token=secret",
		"user:secret@example.com:acme/site.git",
	} {
		_, err := NewGitConnector(reg, map[string]string{"repo": address})
		require.Error(t, err, address)
		assert.NotContains(t, err.Error(), "sec", address)
	}

	git, err := NewGitConnector(reg, map[string]string{"repo": "https://user:secret@example.com/acme/site.git?token=secret"})
	require.NoError(t, err)
	assert.Equal(t, "git-site.git", git.ID())
	assert.Regexp(t, "^neokapi-git-site.git-[0-9a-f]{16}$", filepath.Base(git.localPath))

	wp, err := NewWordPressConnector(map[string]string{"url": "https://user:secret@example.com/blog"})
	require.NoError(t, err)
	assert.Equal(t, "wp-https-example.com-blog", wp.ID())
}

// WordPress reads and writes report the failure and not the site's address.
func TestWordPress_NamesNoCredentialOfTheSite(t *testing.T) {
	srv := setupWordPressServer(t)
	site := strings.Replace(withTestNetwork(t, srv), "://", "://secret:secret@", 1)
	srv.Close()

	c, err := NewWordPressConnector(map[string]string{"url": site})
	require.NoError(t, err)
	_, err = c.List(t.Context())
	require.ErrorContains(t, err, "fetch posts: Get:")
	assert.NotContains(t, err.Error(), "secret")

	err = c.Publish(t.Context(), []*platconn.ContentItem{{Metadata: map[string]string{"wp_id": "1"}}}, platconn.PublishOptions{})
	require.ErrorContains(t, err, "update post 1: Post:")
	assert.NotContains(t, err.Error(), "secret")
}
