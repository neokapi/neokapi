package project

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The content index is an optimization of the walk, so its contract is
// equivalence: a walk that lists directories from the index returns what a
// walk that reads every directory returns. These walk a tree with and without
// the index after each change a directory's modification time must reveal.

// indexWalk expands patterns over root with the content index on or off, and
// returns the matches and how many directories the walk read.
func indexWalk(t *testing.T, root string, patterns []string, indexed bool) ([][]string, int64) {
	t.Helper()
	opts := GlobOptions{FilesOnly: true}
	if indexed {
		prev := KeepContentIndex
		KeepContentIndex = true
		t.Cleanup(func() { KeepContentIndex = prev })
		// The index joins a cache directory another part of kapi made.
		require.NoError(t, os.MkdirAll(LayoutAt(root).CacheDir(), 0o755))
		opts.listings = openDirListings(root)
		require.NotNil(t, opts.listings)
	}
	before := dirListingsRead.Load()
	out, err := ExpandGlobs(root, patterns, opts)
	require.NoError(t, err)
	opts.listings.close()
	return out, dirListingsRead.Load() - before
}

// ageDirs moves every directory under root an hour into the past, as time
// does between two commands, so its listing can be trusted.
func ageDirs(t *testing.T, root string) {
	t.Helper()
	at := time.Now().Add(-time.Hour)
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		return os.Chtimes(path, at, at)
	}))
}

// requireIndexEquivalent walks without the index, then through it twice, and
// requires one result. The second indexed walk reads no directory.
func requireIndexEquivalent(t *testing.T, root string, patterns []string) [][]string {
	t.Helper()
	want, _ := indexWalk(t, root, patterns, false)
	first, _ := indexWalk(t, root, patterns, true)
	ageDirs(t, root)
	_, _ = indexWalk(t, root, patterns, true)
	warm, read := indexWalk(t, root, patterns, true)
	assert.Equal(t, want, first, "the walk that records the index matches the walk without it")
	assert.Equal(t, want, warm, "the walk served from the index matches the walk without it")
	assert.Zero(t, read, "a walk over an unchanged tree reads no directory")
	return want
}

func TestContentIndex_NoticesEveryChangeToTheTree(t *testing.T) {
	t.Setenv("KAPI_NO_CONTENT_INDEX", "")
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	write := func(rel string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(rel), 0o644))
	}
	for _, rel := range []string{"docs/a.md", "docs/guide/b.md", "src/c.json", "outside/d.md"} {
		write(rel)
	}
	patterns := []string{"docs/**/*.md", "src/*.json"}
	requireIndexEquivalent(t, root, patterns)

	steps := []struct {
		name   string
		change func()
	}{
		{"a file added to a directory", func() { write("docs/guide/e.md") }},
		{"a file removed", func() { require.NoError(t, os.Remove(filepath.Join(root, "docs/a.md"))) }},
		{"a file renamed", func() {
			require.NoError(t, os.Rename(filepath.Join(root, "docs/guide/e.md"), filepath.Join(root, "docs/guide/f.md")))
		}},
		{"a directory added", func() { write("docs/new/deep/g.md") }},
		{"a directory removed", func() { require.NoError(t, os.RemoveAll(filepath.Join(root, "docs/new"))) }},
		{"a directory replaced by a file of its name", func() {
			require.NoError(t, os.RemoveAll(filepath.Join(root, "docs/guide")))
			write("docs/guide")
		}},
		{"a directory replaced by a link out of the root", func() {
			require.NoError(t, os.Remove(filepath.Join(root, "docs/guide")))
			require.NoError(t, os.Symlink(filepath.Join(filepath.Dir(root), "elsewhere"), filepath.Join(root, "docs/guide")))
		}},
	}
	for _, step := range steps {
		t.Log(step.name)
		step.change()
		requireIndexEquivalent(t, root, patterns)
	}
}

// A directory changed in the same clock tick as the read that recorded it is
// listed again rather than trusted.
func TestContentIndex_DoesNotTrustARecentListing(t *testing.T) {
	t.Setenv("KAPI_NO_CONTENT_INDEX", "")
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.md"), nil, 0o644))
	_, _ = indexWalk(t, root, []string{"*.md"}, true)
	_, read := indexWalk(t, root, []string{"*.md"}, true)
	assert.Positive(t, read, "a directory modified within the racy window is read again")
}

// A resolution creates no directory: with no cache directory yet, the index
// is not written.
func TestContentIndex_CreatesNoDirectory(t *testing.T) {
	t.Setenv("KAPI_NO_CONTENT_INDEX", "")
	prev := KeepContentIndex
	KeepContentIndex = true
	t.Cleanup(func() { KeepContentIndex = prev })
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.md"), nil, 0o644))
	ageDirs(t, root)
	l := openDirListings(root)
	_, err = ExpandGlobs(root, []string{"*.md"}, GlobOptions{FilesOnly: true, listings: l})
	require.NoError(t, err)
	l.close()
	_, err = os.Stat(LayoutAt(root).CacheDir())
	assert.True(t, os.IsNotExist(err), "the cache directory is not created")
}

// Switched off, the index is neither read nor written.
func TestContentIndex_Off(t *testing.T) {
	t.Setenv("KAPI_NO_CONTENT_INDEX", "1")
	prev := KeepContentIndex
	KeepContentIndex = true
	t.Cleanup(func() { KeepContentIndex = prev })
	assert.Nil(t, openDirListings(t.TempDir()))
}
