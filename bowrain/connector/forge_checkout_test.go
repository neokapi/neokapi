package connector

import (
	"context"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/safehttp"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
)

// gitHost is a git host on https that serves acme/site to one token, and
// remembers every token it was sent.
type gitHost struct {
	repo  string // the address of its repository
	token string
	bare  string // the repository on disk

	mu   sync.Mutex
	sent map[string]bool
}

// changeToken gives the host another token, and forgets the ones it was sent.
func (h *gitHost) changeToken(token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.token, h.sent = token, map[string]bool{}
}

func (h *gitHost) tokens() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for token := range h.sent {
		out = append(out, token)
	}
	return out
}

// checkoutRoot moves the directory of the forge checkouts for one test.
func checkoutRoot(t *testing.T) string {
	t.Helper()
	prev := forgeCheckoutRoot
	forgeCheckoutRoot = filepath.Join(t.TempDir(), "checkouts")
	t.Cleanup(func() { forgeCheckoutRoot = prev })
	return forgeCheckoutRoot
}

// gitHosts starts one git host for each name. git reaches them through the
// address policy: the names resolve to a public address, git is pinned to it,
// and a git first on the path dials this machine in its place.
func gitHosts(t *testing.T, names ...string) []*gitHost {
	t.Helper()
	requireGit(t)
	if runtime.GOOS == "windows" {
		t.Skip("the git first on the path is a shell script")
	}
	real, err := exec.LookPath("git")
	require.NoError(t, err)
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(`#!/bin/sh
n=$#
while [ "$n" -gt 0 ]; do
  a=$1; shift; n=$((n-1))
  case "$a" in http.curloptResolve=*) a="${a%:*}:127.0.0.1" ;; esac
  set -- "$@" "$a"
done
exec "`+real+`" "$@"
`), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_SSL_NO_VERIFY", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Cleanup(safehttp.InstallTestNetwork(safehttp.WithLookup(func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr(publicGitAddr)}, nil
	})))

	var hosts []*gitHost
	for _, name := range names {
		root := t.TempDir()
		h := &gitHost{token: "token-of-" + name, bare: filepath.Join(root, "acme", "site.git"), sent: map[string]bool{}}
		gitRun(t, root, "init", "-q", "--bare", "-b", "main", h.bare)
		gitRun(t, h.bare, "config", "http.receivepack", "true")
		seed := t.TempDir()
		gitRun(t, seed, "init", "-q", "-b", "main")
		require.NoError(t, os.WriteFile(filepath.Join(seed, "README.md"), []byte("Words of "+name+"\n"), 0o644))
		gitRun(t, seed, "add", "-A")
		gitRun(t, seed, "commit", "-q", "-m", "seed")
		gitRun(t, seed, "push", "-q", h.bare, "main")

		serve := &cgi.Handler{
			Path: real, Args: []string{"http-backend"},
			Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"},
		}
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, token, ok := r.BasicAuth()
			h.mu.Lock()
			if ok {
				h.sent[token] = true
			}
			admitted := token == h.token
			h.mu.Unlock()
			if !admitted {
				w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			serve.ServeHTTP(w, r)
		}))
		t.Cleanup(srv.Close)
		u, err := url.Parse(srv.URL)
		require.NoError(t, err)
		h.repo = "https://" + name + ".example.com:" + u.Port() + "/acme/site.git"
		hosts = append(hosts, h)
	}
	return hosts
}

// forgeAt builds the connector of a workspace for the repository of h. Every
// one has the same id, as the server gives connectors that name none.
func forgeAt(t *testing.T, workspace string, h *gitHost) *ForgeConnector {
	t.Helper()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	c, err := NewForgeConnector(reg, map[string]string{
		"repo": h.repo, "token": h.token, "project_id": "p", WorkspaceConfigKey: workspace,
	})
	require.NoError(t, err)
	c.newClient = func(string) forge.Client { return &fakeForgeClient{} }
	return c
}

// words reads the text of the repository through the connector.
func words(t *testing.T, c platconn.IntegrationConnector) string {
	t.Helper()
	items, err := c.Fetch(t.Context(), platconn.FetchOptions{})
	require.NoError(t, err)
	var out []string
	for _, item := range items {
		for _, b := range item.Blocks {
			out = append(out, b.SourceText())
		}
	}
	return strings.Join(out, "\n")
}

// deliver publishes the French README of the repository.
func deliver(t *testing.T, c *ForgeConnector) error {
	t.Helper()
	_, err := c.Publish(t.Context(), []platconn.DocumentTranslation{readme(t, c)}, platconn.PublishOptions{})
	return err
}

func readme(t *testing.T, c *ForgeConnector) platconn.DocumentTranslation {
	t.Helper()
	doc := translated(t, c, "README.md", "README.fr.md", nil)
	for i := range doc.Texts {
		doc.Texts[i].Translation, doc.Texts[i].Current = []model.Run{model.TextR("Bonjour")}, true
	}
	return doc
}

// delivered reports whether the delivery branch reached the host.
func delivered(t *testing.T, h *gitHost) bool {
	t.Helper()
	return strings.Contains(gitRun(t, h.bare, "branch", "--list", DefaultDeliveryBranch), DefaultDeliveryBranch)
}

// Two workspaces whose connectors have the same id and whose repositories have
// the same path each read and deliver to their own host with their own token,
// whichever comes first.
func TestForgeConnector_EachWorkspaceHasItsOwnCheckout(t *testing.T) {
	for _, order := range [][2]int{{0, 1}, {1, 0}} {
		hosts := gitHosts(t, "one", "two")
		checkoutRoot(t)
		for _, i := range order {
			c := forgeAt(t, "ws-"+hosts[i].token, hosts[i])
			assert.Equal(t, "Words of "+strings.TrimPrefix(hosts[i].token, "token-of-"), words(t, c))
			require.NoError(t, deliver(t, c))
		}
		for _, h := range hosts {
			assert.Equal(t, []string{h.token}, h.tokens(), "a host is sent its own token only")
			assert.True(t, delivered(t, h))
		}
	}
}

// A checkout that reads from or writes to another address than the connector's
// own is thrown away, and the repository is cloned again.
func TestForgeConnector_ReplacesACheckoutOfAnotherRepository(t *testing.T) {
	for name, point := range map[string]func(t *testing.T, dir string, own, other *gitHost){
		"another repository": func(t *testing.T, dir string, _, other *gitHost) {
			require.NoError(t, os.RemoveAll(dir))
			gitRun(t, filepath.Dir(dir), "clone", "-q", other.bare, dir)
			gitRun(t, dir, "remote", "set-url", "origin", other.repo)
		},
		"another address to push to": func(t *testing.T, dir string, _, other *gitHost) {
			gitRun(t, dir, "remote", "set-url", "--push", "origin", other.repo)
		},
		"a second address to push to": func(t *testing.T, dir string, own, other *gitHost) {
			gitRun(t, dir, "remote", "set-url", "--push", "origin", own.repo)
			gitRun(t, dir, "remote", "set-url", "--add", "--push", "origin", other.repo)
		},
		"an address rewritten in its config": func(t *testing.T, dir string, own, other *gitHost) {
			gitRun(t, dir, "config", "url."+other.repo+".insteadOf", own.repo)
		},
		"no origin": func(t *testing.T, dir string, _, _ *gitHost) {
			gitRun(t, dir, "remote", "remove", "origin")
		},
	} {
		t.Run(name, func(t *testing.T) {
			hosts := gitHosts(t, "one", "two")
			checkoutRoot(t)
			own, other := hosts[0], hosts[1]
			c := forgeAt(t, "ws", own)
			require.Equal(t, "Words of one", words(t, c))
			point(t, c.git.localPath, own, other)

			require.NoError(t, deliver(t, c))
			assert.Equal(t, "Words of one", words(t, c))
			assert.True(t, delivered(t, own))
			assert.Empty(t, other.tokens(), "the other host is sent nothing")
			assert.False(t, delivered(t, other))
		})
	}
}

// Whatever a command contacts, the token goes to the connector's own host.
func TestForgeConnector_SendsItsTokenToItsOwnHostOnly(t *testing.T) {
	hosts := gitHosts(t, "one", "two")
	checkoutRoot(t)
	c := forgeAt(t, "ws", hosts[0])
	require.NoError(t, c.authGit(t.Context()))

	for i, h := range hosts {
		cmd, err := c.git.remoteGitCommand(t.Context(), h.repo, "ls-remote", "--", h.repo)
		require.NoError(t, err)
		out, err := cmd.CombinedOutput()
		if i == 0 {
			require.NoError(t, err, string(out))
			assert.Equal(t, []string{h.token}, h.tokens())
		} else {
			require.Error(t, err)
			assert.Empty(t, h.tokens())
		}
	}
}

// A connector whose settings changed keeps its id. It reads the repository and
// the branch it is given now, with the token it is given now.
func TestForgeConnector_ChangedSettingsKeepNoCheckoutAndNoToken(t *testing.T) {
	hosts := gitHosts(t, "one", "two")
	checkoutRoot(t)
	require.Equal(t, "Words of one", words(t, forgeAt(t, "ws", hosts[0])))

	require.Equal(t, "Words of two", words(t, forgeAt(t, "ws", hosts[1])), "another repository")
	assert.Equal(t, []string{hosts[1].token}, hosts[1].tokens())

	was := hosts[0].token
	hosts[0].changeToken("a-new-token")
	require.Equal(t, "Words of one", words(t, forgeAt(t, "ws", hosts[0])), "another token")
	assert.Equal(t, []string{"a-new-token"}, hosts[0].tokens())
	assert.NotContains(t, gitRun(t, forgeAt(t, "ws", hosts[0]).git.localPath, "config", "--list"), was, "no token is stored in the checkout")

	seed := t.TempDir()
	gitRun(t, seed, "clone", "-q", hosts[0].bare, "site")
	gitRun(t, filepath.Join(seed, "site"), "checkout", "-q", "-b", "next")
	require.NoError(t, os.WriteFile(filepath.Join(seed, "site", "README.md"), []byte("Words of next\n"), 0o644))
	gitRun(t, filepath.Join(seed, "site"), "commit", "-q", "-am", "next")
	gitRun(t, filepath.Join(seed, "site"), "push", "-q", "origin", "next")
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	c, err := NewForgeConnector(reg, map[string]string{
		"repo": hosts[0].repo, "token": hosts[0].token, "project_id": "p", WorkspaceConfigKey: "ws", "branch": "next",
	})
	require.NoError(t, err)
	c.newClient = func(string) forge.Client { return &fakeForgeClient{} }
	assert.Equal(t, "Words of next", words(t, c), "another branch")
	require.NoError(t, deliver(t, c))
	assert.True(t, delivered(t, hosts[0]))
}
