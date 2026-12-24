//go:build unix

package rootpath

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A file reached through a link is refused even when the link stays inside
// the root, at the file or at a directory on the way; a plain file opens.
func TestOpenRegularNoLink(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "d"), 0o700))
	plain := filepath.Join(root, "d", "f")
	require.NoError(t, os.WriteFile(plain, []byte("x"), 0o600))
	require.NoError(t, os.Symlink(plain, filepath.Join(root, "link")))
	require.NoError(t, os.Symlink(filepath.Join(root, "d"), filepath.Join(root, "dirlink")))

	f, err := OpenRegularNoLink(root, plain)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	_, err = OpenRegularNoLink(root, filepath.Join(root, "link"))
	require.ErrorContains(t, err, "symbolic link")
	_, err = OpenRegularNoLink(root, filepath.Join(root, "dirlink", "f"))
	require.ErrorContains(t, err, "symbolic link")
}

// CheckNoLink names the first link on the way, answers nothing for a path that
// has none yet, and looks at nothing above the root.
func TestCheckNoLink(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "d"), 0o700))
	require.NoError(t, os.Symlink("d", filepath.Join(root, "dirlink")))
	require.NoError(t, os.Symlink("none", filepath.Join(root, "dangling")))
	via := filepath.Join(t.TempDir(), "via")
	require.NoError(t, os.Symlink(root, via))

	require.NoError(t, CheckNoLink(root, filepath.Join(root, "d", "new", "f")))
	require.NoError(t, CheckNoLink(via, filepath.Join(via, "d", "f")))
	for path, link := range map[string]string{
		"dirlink": "dirlink", "dirlink/new/f": "dirlink", "dangling": "dangling", "dangling/f": "dangling",
	} {
		var got *LinkError
		require.ErrorAs(t, CheckNoLink(root, filepath.Join(root, filepath.FromSlash(path))), &got, path)
		require.Equal(t, LinkError{Path: path, Link: link}, *got)
	}
	require.EqualError(t, CheckNoLink(root, filepath.Join(root, "dirlink", "f")), "dirlink/f: dirlink is a symbolic link")
	require.EqualError(t, CheckNoLink(root, filepath.Join(root, "dirlink")), "dirlink is a symbolic link")
}
