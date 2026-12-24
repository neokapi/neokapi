//go:build e2e

package server

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// kapiCheckout is a project folder and the kapi and kapi-bowrain binaries,
// built from this repository, that run in it with a home of their own.
type kapiCheckout struct {
	dir string
	bin string
	env []string
}

// newKapiCheckout builds both binaries and writes a project of one document.
func newKapiCheckout(t *testing.T) *kapiCheckout {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	require.NoError(t, err)
	home := t.TempDir()
	plugin := filepath.Join(home, "plugins", "bowrain")
	require.NoError(t, os.MkdirAll(plugin, 0o755))
	c := &kapiCheckout{dir: t.TempDir(), bin: filepath.Join(home, "kapi")}
	for _, b := range []struct{ out, module, pkg string }{
		{c.bin, "kapi", "./cmd/kapi"},
		{filepath.Join(plugin, "kapi-bowrain"), filepath.Join("bowrain", "plugin"), "./cmd/kapi-bowrain"},
	} {
		build := exec.CommandContext(t.Context(), "go", "build", "-tags", "fts5", "-o", b.out, b.pkg)
		build.Dir = filepath.Join(repo, b.module)
		out, err := build.CombinedOutput()
		require.NoError(t, err, "build %s: %s", b.pkg, out)
	}
	manifest, err := os.ReadFile(filepath.Join(repo, "bowrain", "plugin", "cmd", "kapi-bowrain", "manifest.json"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(plugin, "manifest.json"), manifest, 0o644))

	// Nothing of the caller's environment reaches kapi, and its home directory
	// is a new one, so it finds no sign-in, project or plugin of this machine.
	scratch := filepath.Join(home, "tmp")
	require.NoError(t, os.MkdirAll(scratch, 0o755))
	c.env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + scratch,
		"KAPI_NO_PROJECT=1", "KAPI_NO_PROGRESS=1", "KAPI_TELEMETRY=0",
		"KAPI_CONFIG_DIR=" + filepath.Join(home, "config"),
		"KAPI_SERVER_CONFIG_DIR=" + filepath.Join(home, "config", "kapi-server"),
		"KAPI_DATA_DIR=" + filepath.Join(home, "data", "kapi"),
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"KAPI_PLUGINS_DIR=" + filepath.Join(home, "plugins"),
		"KAPI_PLUGINS_DIR_ONLY=1", "KAPI_PARSE_CACHE_DIR=",
		"KAPI_SERVER_URL=" + getServerURL(),
	}

	c.write(t, "docs/guide.md", "# Harbour guide\n\nMoor the boat before you unload.\n")
	c.write(t, "kapi.yaml", `version: v1
name: unclaimed-harbour
defaults:
  source_language: en
  target_languages: [fr]
collections:
  - name: docs
    content:
      - path: docs/guide.md
        target: docs/{lang}/guide.md
`)
	return c
}

func (c *kapiCheckout) write(t *testing.T, name, content string) {
	t.Helper()
	path := filepath.Join(c.dir, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

// kapi runs a command in the checkout, signed in with token unless it is
// empty, and returns what it printed.
func (c *kapiCheckout) kapi(t *testing.T, token string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), c.bin, args...)
	cmd.Dir = c.dir
	cmd.Env = append(slices.Clone(c.env), "KAPI_SERVER_TOKEN="+token)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "kapi %s: %s", strings.Join(args, " "), out)
	return string(out)
}

// TestUnclaimedProjectE2E: a person with no account connects a project and
// pushes it, reads it back, and claims it once they have signed in. The push
// before the claim carries the content alone, and the first one after it
// carries the project's context too.
func TestUnclaimedProjectE2E(t *testing.T) {
	c := newKapiCheckout(t)
	recipe := filepath.Join(c.dir, "kapi.yaml")

	c.kapi(t, "", "init", "--agents", "none", "--no-rules-files", "--server="+getServerURL(), "--anonymous")

	pushed := c.kapi(t, "", "push", "-p", recipe)
	assert.Contains(t, pushed, "Pushed 2 blocks")
	assert.Contains(t, pushed, "the project is in no workspace on the server")
	assert.Contains(t, c.kapi(t, "", "status", "-p", recipe), "0 to push")
	assert.Contains(t, c.kapi(t, "", "ls", "-p", recipe), "synced")
	pulled := c.kapi(t, "", "pull", "-p", recipe)
	assert.NotContains(t, pulled, "WARN")

	stamp := time.Now().UnixMilli()
	token := tokenFor(t, fmt.Sprintf("harbour-%d@example.com", stamp), "Harbour")
	// Choosing a name on the first visit makes the workspace a claim goes to.
	resp := apiRequest(t, http.MethodPost, "/api/v1/auth/me/onboarding", token, fmt.Sprintf(`{"slug":"harbour-e2e-%d"}`, stamp))
	require.Less(t, resp.StatusCode, 300)
	resp.Body.Close()
	c.kapi(t, token, "auth", "claim", "-p", recipe)
	c.write(t, "docs/guide.md", "# Harbour guide\n\nMoor the boat before you unload.\n\nTie two lines at the bow.\n")
	pushed = c.kapi(t, token, "push", "-p", recipe)
	assert.Contains(t, pushed, "Pushed 1 blocks")
	assert.Contains(t, pushed, "Context: stored")
}
