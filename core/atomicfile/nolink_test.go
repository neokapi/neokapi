//go:build unix

package atomicfile_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/atomicfile"
	"github.com/neokapi/neokapi/core/rootpath"
)

func TestReplaceWithinNoLinkWritesAFileOfItsOwn(t *testing.T) {
	root, _ := withinTree(t)
	held := filepath.Join(root, "site", "app.json")
	require.NoError(t, os.WriteFile(held, []byte("before"), 0o600))
	require.NoError(t, atomicfile.ReplaceWithinNoLink(root, held, []byte("after")))
	b, err := os.ReadFile(held)
	require.NoError(t, err)
	assert.Equal(t, "after", string(b))
	info, err := os.Stat(held)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "a file keeps its mode")

	made := filepath.Join(root, "site", "fr", "sub", "app.json")
	require.NoError(t, atomicfile.ReplaceWithinNoLink(root, made, []byte("new")))
	b, err = os.ReadFile(made)
	require.NoError(t, err)
	assert.Equal(t, "new", string(b))

	// A link above the root is how the root is named, and no link of the tree.
	via := filepath.Join(t.TempDir(), "via")
	require.NoError(t, os.Symlink(root, via))
	require.NoError(t, atomicfile.ReplaceWithinNoLink(via, filepath.Join(via, "site", "via.json"), []byte("via")))
	assert.FileExists(t, filepath.Join(root, "site", "via.json"))
}

func TestReplaceWithinNoLinkRefusesALink(t *testing.T) {
	for _, tc := range []struct{ name, link, to, path string }{
		{"the file", "app.json", "site/app.json", "app.json"},
		{"the file, to nothing", "app.json", "site/none.json", "app.json"},
		{"the file, out of the root", "app.json", "../outside/app.json", "app.json"},
		{"a directory", "fr", "site", "fr/app.json"},
		{"a directory, with a new one below", "fr", "site", "fr/new/app.json"},
		{"a directory, out of the root", "fr", "../outside", "fr/new/app.json"},
		{"a directory, to nothing", "fr", "none", "fr/app.json"},
		{"a directory further down", "site/fr", "../site", "site/fr/app.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, outside := withinTree(t)
			held := filepath.Join(root, "site", "app.json")
			require.NoError(t, os.WriteFile(held, []byte("held"), 0o644))
			require.NoError(t, os.Symlink(filepath.FromSlash(tc.to), filepath.Join(root, filepath.FromSlash(tc.link))))

			err := atomicfile.ReplaceWithinNoLink(root, filepath.Join(root, filepath.FromSlash(tc.path)), []byte("written"))
			var link *rootpath.LinkError
			require.ErrorAs(t, err, &link)
			assert.Equal(t, rootpath.LinkError{Path: tc.path, Link: tc.link}, *link)

			b, err := os.ReadFile(held)
			require.NoError(t, err)
			assert.Equal(t, "held", string(b))
			assert.NoDirExists(t, filepath.Join(root, "site", "new"))
			assert.NoDirExists(t, filepath.Join(root, "none"))
			assertEmpty(t, outside)
			to, err := os.Readlink(filepath.Join(root, filepath.FromSlash(tc.link)))
			require.NoError(t, err)
			assert.Equal(t, filepath.FromSlash(tc.to), to, "the link stays")
		})
	}
}

func TestReplaceWithinNoLinkRefusesWhatIsNoFileOfTheRoot(t *testing.T) {
	root, outside := withinTree(t)
	var escape *rootpath.EscapeError
	require.ErrorAs(t, atomicfile.ReplaceWithinNoLink(root, filepath.Join(outside, "app.json"), []byte("x")), &escape)
	require.ErrorAs(t, atomicfile.ReplaceWithinNoLink(root, root, []byte("x")), &escape)
	require.Error(t, atomicfile.ReplaceWithinNoLink(root, filepath.Join(root, "site"), []byte("x")), "a directory is no file")
	require.NoError(t, os.WriteFile(filepath.Join(root, "file"), []byte("held"), 0o644))
	require.Error(t, atomicfile.ReplaceWithinNoLink(root, filepath.Join(root, "file", "app.json"), []byte("x")), "a file is no directory")
	assertEmpty(t, outside)
}
