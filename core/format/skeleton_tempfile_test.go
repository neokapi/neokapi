package format

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// skeletonFilesIn counts the temp skeleton files in dir.
func skeletonFilesIn(t *testing.T, dir string) int {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "neokapi-skeleton-*"))
	require.NoError(t, err)
	return len(matches)
}

// A process that dies with a store open (a test timeout, a kill, a crash)
// never reaches Close. Where the platform can unlink an open file, the store
// leaves nothing behind in that case either: its file has no name from the
// moment it is created.
func TestATempSkeletonStoreLeavesNoFileWhileOpen(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	require.Equal(t, dir, os.TempDir())

	store, err := NewSkeletonStore()
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	store.WriteText([]byte("<p>"))
	store.WriteRef("tu1")
	store.WriteText([]byte("</p>"))

	data, err := store.Bytes()
	require.NoError(t, err)
	assert.NotEmpty(t, data, "Bytes reads the stream back through the open descriptor")

	require.NoError(t, store.Flush())
	var got []SkeletonEntry
	for {
		entry, nerr := store.Next()
		if errors.Is(nerr, io.EOF) {
			break
		}
		require.NoError(t, nerr)
		got = append(got, entry)
	}
	assert.Equal(t, []SkeletonEntry{
		{Type: SkeletonText, Data: []byte("<p>")},
		{Type: SkeletonRef, Data: []byte("tu1")},
		{Type: SkeletonText, Data: []byte("</p>")},
	}, got)

	want := 1
	if unlinkOpenTempFiles {
		want = 0
	}
	assert.Equal(t, want, skeletonFilesIn(t, dir), "skeleton files in TMPDIR while the store is open")

	require.NoError(t, store.Close())
	assert.Zero(t, skeletonFilesIn(t, dir), "skeleton files in TMPDIR after Close")
}

// A store whose writes fail still leaves no file once Close returns, and Close
// reports the failure.
func TestATempSkeletonStoreThatFailsToWriteLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)

	store, err := NewSkeletonStore()
	require.NoError(t, err)
	// Close the descriptor under the store, so the next flush fails.
	require.NoError(t, store.file.Close())

	store.WriteText(make([]byte, 64<<10)) // larger than the bufio buffer, so it writes through
	require.Error(t, store.Close())
	assert.Zero(t, skeletonFilesIn(t, dir), "skeleton files in TMPDIR after a failed store is closed")
}
