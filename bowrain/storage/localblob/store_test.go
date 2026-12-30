package localblob

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUploadAndDownload(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	require.NoError(t, err)

	ctx := t.Context()
	data := []byte("hello blob storage")

	ref, err := s.Upload(ctx, data, storage.UploadOptions{ContentType: "text/plain"})
	require.NoError(t, err)
	assert.NotEmpty(t, ref.Key)
	assert.Equal(t, int64(len(data)), ref.Size)
	assert.Equal(t, "text/plain", ref.ContentType)

	// Download and verify content.
	rc, err := s.Download(ctx, ref.Key)
	require.NoError(t, err)
	defer rc.Close()

	got := make([]byte, 1024)
	n, _ := rc.Read(got)
	assert.Equal(t, data, got[:n])
}

func TestDedup(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	require.NoError(t, err)

	ctx := t.Context()
	data := []byte("dedup test data")

	ref1, err := s.Upload(ctx, data, storage.UploadOptions{})
	require.NoError(t, err)

	ref2, err := s.Upload(ctx, data, storage.UploadOptions{})
	require.NoError(t, err)

	assert.Equal(t, ref1.Key, ref2.Key, "same data should produce same key")
}

func TestExists(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	require.NoError(t, err)

	ctx := t.Context()

	exists, err := s.Exists(ctx, "nonexistent")
	require.NoError(t, err)
	assert.False(t, exists)

	ref, err := s.Upload(ctx, []byte("exists test"), storage.UploadOptions{})
	require.NoError(t, err)

	exists, err = s.Exists(ctx, ref.Key)
	require.NoError(t, err)
	assert.True(t, exists)
}

func TestDelete(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	require.NoError(t, err)

	ctx := t.Context()

	ref, err := s.Upload(ctx, []byte("delete me"), storage.UploadOptions{})
	require.NoError(t, err)

	err = s.Delete(ctx, ref.Key)
	require.NoError(t, err)

	exists, err := s.Exists(ctx, ref.Key)
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestDownloadNotFound(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	require.NoError(t, err)

	_, err = s.Download(t.Context(), "nonexistent")
	assert.ErrorIs(t, err, storage.ErrBlobNotFound)
}

func TestPreSignedURLsNotSupported(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	require.NoError(t, err)

	ctx := t.Context()

	_, err = s.GenerateUploadURL(ctx, "key", storage.SignOptions{})
	require.ErrorIs(t, err, storage.ErrNotSupported)

	_, err = s.GenerateDownloadURL(ctx, "key", storage.SignOptions{})
	assert.ErrorIs(t, err, storage.ErrNotSupported)
}

// TestKeysOutsideTheStoreAreNotResolved pins the rule that a storage key names
// a blob this store issued and nothing else. Keys reach the store from client
// input — a sync manifest's chunk hashes, an asset-existence probe — so a key
// that is not a SHA-256 digest must never be resolved into a path and tried.
func TestKeysOutsideTheStoreAreNotResolved(t *testing.T) {
	root := t.TempDir()
	// A file next to the store root: the kind of neighbour a traversal key
	// would try to reach.
	outside := filepath.Join(root, "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("not a blob"), 0o600))

	s, err := New(filepath.Join(root, "blobs"))
	require.NoError(t, err)
	ctx := t.Context()

	keys := []struct {
		name string
		key  string
	}{
		{"parent traversal", "../outside.txt"},
		{"nested traversal", "../../etc/passwd"},
		{"traversal through the shard split", "..%2f..%2foutside.txt"},
		{"absolute path", "/etc/passwd"},
		{"absolute path into the temp dir", outside},
		{"empty", ""},
		{"short non-hex", "ab"},
		{"non-hex of digest length", strings.Repeat("z", 64)},
		{"uppercase hex", strings.ToUpper(strings.Repeat("ab", 32))},
		{"digest with a trailing segment", strings.Repeat("ab", 32) + "/../../outside.txt"},
		{"digest with a null byte", strings.Repeat("ab", 32) + "\x00"},
	}

	for _, tc := range keys {
		t.Run(tc.name, func(t *testing.T) {
			// Download reports a miss rather than opening the file.
			rc, err := s.Download(ctx, tc.key)
			if err == nil {
				rc.Close()
				t.Fatalf("Download(%q) resolved to a readable file", tc.key)
			}
			require.ErrorIs(t, err, storage.ErrBlobNotFound)

			// Exists answers false — callers use it to validate input, so a
			// malformed key is an answer, not a failure.
			exists, err := s.Exists(ctx, tc.key)
			require.NoError(t, err)
			assert.False(t, exists)

			// Delete is a no-op and leaves the neighbouring file alone.
			require.NoError(t, s.Delete(ctx, tc.key))
			assert.FileExists(t, outside, "Delete(%q) must not reach outside the store", tc.key)
		})
	}
}

// TestUploadSessionsStayInsideTheStore covers the staging directory, whose ID
// is a caller-chosen label rather than a digest and so is held to the weaker
// rule that it must be one ordinary path segment.
func TestUploadSessionsStayInsideTheStore(t *testing.T) {
	root := t.TempDir()
	victim := filepath.Join(root, "victim")
	require.NoError(t, os.MkdirAll(victim, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("keep"), 0o600))

	s, err := New(filepath.Join(root, "blobs"))
	require.NoError(t, err)
	ctx := t.Context()

	for _, id := range []string{"../victim", "../../victim", "/tmp", "", ".", ".."} {
		t.Run("id="+id, func(t *testing.T) {
			_, err := s.InitUpload(ctx, id)
			require.Error(t, err)
			require.Error(t, s.StageChunk(ctx, id, 0, []byte("x")))
			require.Error(t, s.CommitUpload(ctx, id, 1))
			// AbortUpload is the dangerous one: it removes a tree.
			require.Error(t, s.AbortUpload(ctx, id))
			assert.DirExists(t, victim)
			assert.FileExists(t, filepath.Join(victim, "keep.txt"))
		})
	}
}

// Verify Store implements BlobStore interface.
var _ storage.BlobStore = (*Store)(nil)

// A staging key stores its content under staging/<owner>/<digest> inside the
// store, and only for content whose SHA-256 is the digest. A key of any other
// shape under staging/ is refused before it reaches the filesystem.
func TestStagingKeys(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	require.NoError(t, err)
	ctx := t.Context()
	data := []byte("staged chunk")
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	key := staging.ChunkKey("ws-a", "p-1", digest)

	ref, err := s.Upload(ctx, data, storage.UploadOptions{Key: key})
	require.NoError(t, err)
	assert.Equal(t, key, ref.Key)
	assert.FileExists(t, filepath.Join(dir, "staging", staging.Owner("ws-a", "p-1"), digest))
	held, err := s.Exists(ctx, key)
	require.NoError(t, err)
	assert.True(t, held)
	held, err = s.Exists(ctx, digest)
	require.NoError(t, err)
	assert.False(t, held, "the staged chunk is not stored under its bare digest")
	rc, err := s.Download(ctx, key)
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	assert.Equal(t, data, got)

	_, err = s.Upload(ctx, []byte("other bytes"), storage.UploadOptions{Key: key})
	require.ErrorIs(t, err, errBadKey, "content whose digest the key does not name is refused")

	owner := staging.Owner("ws-a", "p-1")
	for _, bad := range []string{
		"staging/../" + digest,
		"staging/" + owner + "/" + digest + "/x",
		"staging/ws-a/" + digest,
		"staging/" + owner + "/../" + digest,
	} {
		_, err := s.Upload(ctx, data, storage.UploadOptions{Key: bad})
		require.ErrorIs(t, err, errBadKey, "upload %q", bad)
		held, err := s.Exists(ctx, bad)
		require.NoError(t, err, "exists %q", bad)
		assert.False(t, held, "exists %q", bad)
		_, err = s.Download(ctx, bad)
		require.Error(t, err, "download %q", bad)
	}

	require.NoError(t, s.Delete(ctx, key))
	held, err = s.Exists(ctx, key)
	require.NoError(t, err)
	assert.False(t, held)
}

// stops is a reader whose connection breaks after some bytes.
type stops struct{ io.Reader }

func (r stops) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// files are the paths of all files in dir.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, filepath.Base(path))
		}
		return err
	}))
	return out
}

func TestUploadStream(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	require.NoError(t, err)
	ctx := t.Context()
	sum := sha256.Sum256([]byte("a picture"))
	key := hex.EncodeToString(sum[:])

	refused := func(why string) {
		t.Helper()
		require.ErrorIs(t, s.UploadStream(ctx, key, strings.NewReader("another picture")), blobverify.ErrContentMismatch, why)
		require.ErrorIs(t, s.UploadStream(ctx, key, stops{strings.NewReader("a pict")}), io.ErrUnexpectedEOF, why)
		require.Error(t, s.UploadStream(ctx, "../../"+key, strings.NewReader("a picture")), why)
	}
	refused("nothing is stored")
	assert.Empty(t, files(t, dir), "an upload that fails leaves nothing behind")

	require.NoError(t, s.UploadStream(ctx, key, strings.NewReader("a picture")))
	refused("the picture is stored")
	require.NoError(t, s.UploadStream(ctx, key, strings.NewReader("a picture")))
	assert.Equal(t, []string{key}, files(t, dir))
	rc, err := s.Download(ctx, key)
	require.NoError(t, err)
	defer rc.Close()
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	assert.Equal(t, "a picture", string(got))
}

func TestListReturnsEveryFileWithItsKey(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	require.NoError(t, err)
	content, err := s.Upload(t.Context(), []byte("content"), storage.UploadOptions{})
	require.NoError(t, err)
	sum := sha256.Sum256([]byte("a part"))
	part, err := s.Upload(t.Context(), []byte("a part"), storage.UploadOptions{
		Key: staging.ChunkKey("ws-1", "prj-1", hex.EncodeToString(sum[:])),
	})
	require.NoError(t, err)
	stored := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(filepath.Join(dir, part.Key), stored, stored))
	for _, stray := range []string{content.Key, "ab/cd/" + content.Key, "staging/" + content.Key, "_uploads/x/chunk-0000"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, stray)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, stray), nil, 0o644))
	}

	keys := map[string]string{}
	require.NoError(t, s.List(t.Context(), func(f blobverify.File) error {
		keys[f.Name] = f.Key
		switch f.Key {
		case part.Key:
			assert.True(t, f.Stored.Equal(stored))
			assert.EqualValues(t, len("a part"), f.Size)
		case content.Key:
			assert.EqualValues(t, len("content"), f.Size)
		}
		return nil
	}))
	assert.Equal(t, map[string]string{
		content.Key[:2] + "/" + content.Key[2:4] + "/" + content.Key: content.Key,
		part.Key:                 part.Key,
		content.Key:              "",
		"ab/cd/" + content.Key:   "",
		"staging/" + content.Key: "",
		"_uploads/x/chunk-0000":  "",
	}, keys)

	stop := errors.New("enough")
	require.ErrorIs(t, s.List(t.Context(), func(blobverify.File) error { return stop }), stop)
}
