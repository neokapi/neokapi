//go:build unix

package connector

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// git connects to the pinned address rather than to whatever DNS answers at
// connect time. The vetted answer for publicGitHost is a documentation-range
// address that real DNS never returns for it, so seeing git try that address
// shows the pin, and not a fresh lookup, chose the destination. A proxy in
// the server's environment is not used, since it would do the connecting.
func TestGitRemoteArgs_GitDialsThePinnedAddress(t *testing.T) {
	requireGit(t)
	fakeGitDNS(t)
	t.Setenv("https_proxy", "http://127.0.0.1:9")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9")
	// Nor is a URL rewrite from the global git configuration or from
	// GIT_CONFIG_* variables the process inherited.
	home := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"),
		[]byte("[url \"https://10.0.0.5:8443/\"]\n\tinsteadOf = https://"+publicGitHost+":8443/\n"), 0o600))
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.https://192.168.1.10:8443/.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://"+publicGitHost+":8443/")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	remote := "https://" + publicGitHost + ":8443/acme/site.git"
	cmd, err := vettedGitCommand(ctx, remote, "ls-remote", "--", remote)
	require.NoError(t, err)
	cmd.Env = append(cmd.Env, "GIT_TRACE_CURL=1", "GIT_TERMINAL_PROMPT=0")
	// The documentation-range address never answers. git dials from a
	// transport helper it starts, so git runs in a process group of its own
	// and the deadline ends the whole group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	out, _ := cmd.CombinedOutput()
	assert.Contains(t, string(out), "Trying "+publicGitAddr+":8443", "git dialed the pinned address")
	assert.NotContains(t, string(out), "127.0.0.1:9", "git went through no proxy")
	assert.NotContains(t, string(out), "10.0.0.5", "git applied no global URL rewrite")
	assert.NotContains(t, string(out), "192.168.1.10", "git applied no inherited URL rewrite")
}
