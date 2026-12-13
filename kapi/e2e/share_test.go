//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestShare_FreshFolder drives `kapi share` on a folder kapi has not been run
// in: the ladder of two rungs, then a place other than Bowrain refused with
// nothing written, then a recipe naming a retired backend refused with the
// backends that replace it.
func TestShare_FreshFolder(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docs", "guide.md"), []byte("# Guide\n\nWe utilise the widget.\n"), 0o644))
	// The isolation env sets KAPI_NO_PROJECT, so the folder is named with -p.
	recipePath := filepath.Join(dir, "kapi.yaml")

	ladder := kapiIn(t, dir, "share", "-p", recipePath)
	assert.True(t, strings.HasPrefix(ladder, "How far your rules reach\n"), ladder)
	assert.Contains(t, ladder, "Managed on Bowrain   kapi share --via bowrain <server-url>")
	assert.NotContains(t, ladder, "With your team")
	assert.NoFileExists(t, recipePath)

	out, err := kapiAllowFail(t, "share", "-p", recipePath, "--via", "folder", t.TempDir())
	require.Error(t, err, out)
	assert.Contains(t, out, `--via "folder" is not a place to share through; use bowrain <server-url>`)
	assert.NoFileExists(t, recipePath, "nothing is written")

	require.NoError(t, os.WriteFile(recipePath, []byte("version: v1\nname: retired\ncontext:\n  backend: git\n"), 0o644))
	out, err = kapiAllowFail(t, "share", "-p", recipePath, "--status")
	require.Error(t, err, out)
	assert.Contains(t, out, "the git backend is retired")
	assert.Contains(t, out, "kapi share --via bowrain <server-url>")
}
