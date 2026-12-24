package connector

import (
	"context"
	"fmt"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/safehttp"
	"github.com/neokapi/neokapi/core/registry"
)

// publicGitHost resolves to a documentation-range address, which the address
// policy accepts; privateGitHost resolves into RFC 1918 space.
const (
	publicGitHost  = "repo.example.com"
	publicGitAddr  = "203.0.113.7"
	privateGitHost = "internal.example.com"
)

// fakeGitDNS answers the policy's lookups for the two test names, so no test
// depends on real DNS. It is process-wide, so its tests do not run in
// parallel.
func fakeGitDNS(t *testing.T) {
	t.Helper()
	t.Cleanup(safehttp.InstallTestNetwork(safehttp.WithLookup(func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case publicGitHost:
			return []netip.Addr{netip.MustParseAddr(publicGitAddr)}, nil
		case privateGitHost:
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
		}
		return nil, fmt.Errorf("unexpected DNS lookup for %q", host)
	})))
}

// refusedGitRemotes are repository URLs on loopback, private and link-local
// addresses, and a name that resolves to a private one, each with and
// without a port.
func refusedGitRemotes() []string {
	var out []string
	for _, host := range []string{"127.0.0.1", "10.0.0.5", "192.168.1.10", "[::1]", "[fd00::1]", "169.254.169.254", "[fe80::1]", privateGitHost} {
		out = append(out, "https://"+host+"/acme/site.git", "https://"+host+":8443/acme/site.git")
	}
	return out
}

// initCheckout makes dir a git checkout whose origin is remote, as a clone
// of remote would leave it.
func initCheckout(t *testing.T, dir, remote string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", dir},
		{"-C", dir, "remote", "add", "origin", remote},
	} {
		out, err := exec.Command("git", args...).CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// Clone, pull and push all refuse a remote on a forbidden address, before
// git runs: the checkout is neither created nor changed.
func TestGitConnector_RefusesPrivateRemotes(t *testing.T) {
	requireGit(t)
	fakeGitDNS(t)
	reg := registry.NewFormatRegistry()

	for _, remote := range refusedGitRemotes() {
		t.Run("clone "+remote, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "checkout")
			c, err := NewGitConnector(reg, map[string]string{"repo": remote, "local_path": dir})
			require.NoError(t, err)
			_, err = c.List(t.Context())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "rejected")
			assert.NoDirExists(t, dir, "nothing was cloned")
		})

		t.Run("pull "+remote, func(t *testing.T) {
			dir := t.TempDir()
			initCheckout(t, dir, remote)
			c, err := NewGitConnector(reg, map[string]string{"repo": remote, "local_path": dir})
			require.NoError(t, err)
			_, err = c.List(t.Context())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "rejected")
		})

		t.Run("push "+remote, func(t *testing.T) {
			dir := t.TempDir()
			initCheckout(t, dir, remote)
			c, err := NewGitConnector(reg, map[string]string{"repo": remote, "local_path": dir})
			require.NoError(t, err)
			err = c.Publish(t.Context(), []*platconn.ContentItem{}, platconn.PublishOptions{Message: "m"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "rejected")
			out, err := exec.Command("git", "-C", dir, "rev-list", "--all").Output()
			require.NoError(t, err)
			assert.Empty(t, strings.TrimSpace(string(out)), "nothing was committed")
		})
	}
}

// A checkout of another repository is refused on pull and push, and stays as it
// is: the server removes only a checkout it made for a forge connector.
func TestGitConnector_RefusesACheckoutOfAnotherRepository(t *testing.T) {
	requireGit(t)
	fakeGitDNS(t)
	reg := registry.NewFormatRegistry()
	dir := t.TempDir()
	initCheckout(t, dir, "https://10.0.0.5:8443/acme/site.git")
	c, err := NewGitConnector(reg, map[string]string{
		"repo": "https://" + publicGitHost + "/acme/site.git", "local_path": dir,
	})
	require.NoError(t, err)

	_, err = c.List(t.Context())
	require.ErrorIs(t, err, errForeignCheckout)
	err = c.Publish(t.Context(), []*platconn.ContentItem{}, platconn.PublishOptions{Message: "m"})
	require.ErrorIs(t, err, errForeignCheckout)
	assert.DirExists(t, filepath.Join(dir, ".git"))
}

// A public remote is pinned to the addresses that were vetted, on the port
// its URL names, with redirects refused.
func TestGitRemoteArgs_PinTheVettedAddress(t *testing.T) {
	fakeGitDNS(t)
	for _, tc := range []struct{ url, pin string }{
		{"https://" + publicGitHost + "/acme/site.git", publicGitHost + ":443:" + publicGitAddr},
		{"https://" + publicGitHost + ":8443/acme/site.git", publicGitHost + ":8443:" + publicGitAddr},
	} {
		args, err := remoteArgs(t.Context(), tc.url)
		require.NoError(t, err)
		assert.Contains(t, args, "http.followRedirects=false")
		assert.Contains(t, args, "http.curloptResolve="+tc.pin)
	}
}

// The remote command's environment carries no proxy, so the pinned address is
// the one git connects to.
func TestGitCommand_DropsProxyVariables(t *testing.T) {
	t.Setenv("https_proxy", "http://10.0.0.9:3128")
	t.Setenv("HTTPS_PROXY", "http://10.0.0.9:3128")
	t.Setenv("ALL_PROXY", "http://10.0.0.9:3128")
	for _, kv := range gitCommand(t.Context(), "version").Env {
		name, _, _ := strings.Cut(kv, "=")
		assert.False(t, isProxyVar(name), "proxy variable %s reached git", name)
	}
}
