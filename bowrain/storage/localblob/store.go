// Package localblob provides a local filesystem implementation of BlobStore.
// It stores blobs as files using git-like sharding: {rootDir}/{key[0:2]}/{key[2:4]}/{key}.
// Pre-signed URL methods return ErrNotSupported, and uploads and downloads go
// through the server (UploadStream, Download).
package localblob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/core/storage"
)

// errBadKey marks a storage key that cannot name a blob in this store. Keys
// arrive from clients (a sync manifest's chunk hashes, an asset lookup), and a
// key is only ever a SHA-256 digest or a staging key (staging.Parse) — so
// anything else is rejected before it reaches the filesystem rather than
// resolved into a path and tried.
var errBadKey = errors.New("invalid blob key")

// blobKeyPattern is the exact shape of a key this store issues: the lowercase
// hex encoding of a SHA-256 digest, as written by Upload and CommitUpload.
var blobKeyPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Store implements storage.BlobStore using the local filesystem.
type Store struct {
	// rootDir is absolute, so every derived path can be checked for
	// containment against it without re-resolving.
	rootDir string
}

// New creates a local blob store rooted at the given directory.
// The directory is created if it does not exist.
func New(rootDir string) (*Store, error) {
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return nil, fmt.Errorf("create blob root: %w", err)
	}
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("resolve blob root: %w", err)
	}
	return &Store{rootDir: abs}, nil
}

// contain joins rel onto the store root and returns the result only if it stays
// inside that root. The shape checks in blobPath and uploadDir already make
// escape impossible; this is the backstop that keeps it impossible if a future
// caller relaxes one of them.
func (s *Store) contain(rel ...string) (string, error) {
	p := filepath.Join(append([]string{s.rootDir}, rel...)...)
	if p != s.rootDir && !strings.HasPrefix(p, s.rootDir+string(filepath.Separator)) {
		return "", errBadKey
	}
	return p, nil
}

// blobPath maps a storage key to its sharded on-disk path:
// {rootDir}/{key[0:2]}/{key[2:4]}/{key}, or {rootDir}/staging/{owner}/{digest}
// for a staging key. The key is validated first — it is a
// path component, so a value like "../../etc/passwd" would otherwise select a
// file outside the store.
func (s *Store) blobPath(key string) (string, error) {
	if owner, digest, ok := staging.Parse(key); ok {
		return s.contain("staging", owner, digest)
	}
	if !blobKeyPattern.MatchString(key) {
		return "", errBadKey
	}
	return s.contain(key[0:2], key[2:4], key)
}

// uploadDir maps a chunked-upload session ID to its staging directory. An
// upload ID is a caller-chosen label rather than a digest, so it is held to the
// weaker rule that it must be one ordinary path segment.
func (s *Store) uploadDir(uploadID string) (string, error) {
	if uploadID == "" || uploadID == "." || uploadID == ".." ||
		strings.ContainsAny(uploadID, `/\`) || strings.Contains(uploadID, "\x00") {
		return "", errBadKey
	}
	return s.contain("_uploads", uploadID)
}

// List lists the files in the store's folder (blobverify.Lister).
func (s *Store) List(ctx context.Context, each func(blobverify.File) error) error {
	return filepath.WalkDir(s.rootDir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return fmt.Errorf("list blobs: %w", err)
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil // It was deleted since the folder was read.
		}
		if err != nil {
			return fmt.Errorf("list blobs: %w", err)
		}
		name, err := filepath.Rel(s.rootDir, path)
		if err != nil {
			return fmt.Errorf("list blobs: %w", err)
		}
		return each(blobverify.File{Name: filepath.ToSlash(name), Key: s.keyOf(path), Size: info.Size(), Stored: info.ModTime()})
	})
}

// keyOf is the key that blobPath maps to path, or "" when no key has this path.
func (s *Store) keyOf(path string) string {
	rel, err := filepath.Rel(s.rootDir, path)
	if err != nil {
		return ""
	}
	for _, key := range []string{filepath.Base(path), filepath.ToSlash(rel)} {
		if p, err := s.blobPath(key); err == nil && p == path {
			return key
		}
	}
	return ""
}

// Upload stores binary content and returns a content-addressed BlobRef, or
// one for opts.Key when it is a staging key whose digest is the content's
// SHA-256. If a blob with the same key already exists, the existing ref is
// returned.
func (s *Store) Upload(_ context.Context, data []byte, opts storage.UploadOptions) (*storage.BlobRef, error) {
	hash := sha256.Sum256(data)
	key := hex.EncodeToString(hash[:])
	if opts.Key != "" {
		_, digest, ok := staging.Parse(opts.Key)
		if !ok || digest != key {
			return nil, errBadKey
		}
		key = opts.Key
	}

	path, err := s.blobPath(key)
	if err != nil {
		return nil, err
	}

	// Dedup: if the file already exists, return without writing.
	if info, err := os.Stat(path); err == nil {
		return &storage.BlobRef{
			Key:         key,
			Size:        info.Size(),
			ContentType: opts.ContentType,
		}, nil
	}

	if err := place(path, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	}); err != nil {
		return nil, err
	}

	return &storage.BlobRef{
		Key:         key,
		Size:        int64(len(data)),
		ContentType: opts.ContentType,
	}, nil
}

// UploadStream stores what r holds under key without keeping it in memory. Only
// bytes whose SHA-256 is the digest the key names are stored. For any other
// bytes it returns blobverify.ErrContentMismatch, and what is stored stays.
func (s *Store) UploadStream(_ context.Context, key string, r io.Reader) error {
	path, err := s.blobPath(key)
	if err != nil {
		return err
	}
	digest, _ := staging.Digest(key)
	return place(path, func(w io.Writer) error {
		h := sha256.New()
		if _, err := io.Copy(io.MultiWriter(w, h), r); err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != digest {
			return blobverify.ErrContentMismatch
		}
		return nil
	})
}

// place creates the file at path with what write writes. The file gets its name
// when all of it is written, so nobody reads a part of it, and a write that
// fails leaves nothing behind.
func place(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create blob directory: %w", err)
	}
	f, err := os.CreateTemp(dir, ".incoming-*")
	if err != nil {
		return fmt.Errorf("create blob: %w", err)
	}
	defer os.Remove(f.Name()) // fails after the rename, which moved the file
	if err := errors.Join(write(f), f.Chmod(0o644), f.Close()); err != nil {
		return fmt.Errorf("write blob: %w", err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("name blob: %w", err)
	}
	return nil
}

// Download retrieves binary content by storage key. A key that this store could
// never have issued is reported as a miss, exactly like a key that is well
// formed but absent — the caller learns nothing about the filesystem from the
// difference.
func (s *Store) Download(_ context.Context, key string) (io.ReadCloser, error) {
	path, err := s.blobPath(key)
	if err != nil {
		return nil, storage.ErrBlobNotFound
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, storage.ErrBlobNotFound
		}
		return nil, fmt.Errorf("open blob: %w", err)
	}
	return f, nil
}

// GenerateUploadURL is not supported by the local filesystem backend.
func (s *Store) GenerateUploadURL(_ context.Context, _ string, _ storage.SignOptions) (string, error) {
	return "", storage.ErrNotSupported
}

// GenerateDownloadURL is not supported by the local filesystem backend.
func (s *Store) GenerateDownloadURL(_ context.Context, _ string, _ storage.SignOptions) (string, error) {
	return "", storage.ErrNotSupported
}

// Delete removes a blob by storage key. Deleting a key this store could never
// have issued is a no-op rather than an error: there is nothing to remove, and
// the request must not be allowed to name a file elsewhere on disk.
func (s *Store) Delete(_ context.Context, key string) error {
	path, err := s.blobPath(key)
	if err != nil {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete blob: %w", err)
	}
	return nil
}

// Exists checks whether a blob with the given key exists. A key this store
// could never have issued does not exist, which is an answer rather than a
// failure — callers use Exists to validate client input.
func (s *Store) Exists(_ context.Context, key string) (bool, error) {
	path, err := s.blobPath(key)
	if err != nil {
		return false, nil
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("stat blob: %w", err)
	}
	return true, nil
}

// ---------------------------------------------------------------------------
// ChunkedBlobStore implementation (Bowrain AD-009)
// ---------------------------------------------------------------------------

func (s *Store) InitUpload(_ context.Context, uploadKey string) (string, error) {
	uploadID := uploadKey // use the key as the upload ID for simplicity
	dir, err := s.uploadDir(uploadID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create upload dir: %w", err)
	}
	return uploadID, nil
}

func (s *Store) StageChunk(_ context.Context, uploadID string, chunkIndex int, data []byte) error {
	dir, err := s.uploadDir(uploadID)
	if err != nil {
		return err
	}
	// chunkIndex is formatted, not concatenated, so it contributes no separators.
	return os.WriteFile(filepath.Join(dir, fmt.Sprintf("chunk-%04d", chunkIndex)), data, 0o644)
}

func (s *Store) CommitUpload(_ context.Context, uploadID string, totalChunks int) error {
	dir, err := s.uploadDir(uploadID)
	if err != nil {
		return err
	}

	// Assemble chunks into final blob.
	var assembled []byte
	for i := range totalChunks {
		path := filepath.Join(dir, fmt.Sprintf("chunk-%04d", i))
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read chunk %d: %w", i, err)
		}
		assembled = append(assembled, data...)
	}

	// Store as a regular blob.
	h := sha256.Sum256(assembled)
	key := hex.EncodeToString(h[:])
	blobPath, err := s.blobPath(key)
	if err != nil {
		return err
	}
	if err := place(blobPath, func(w io.Writer) error {
		_, err := w.Write(assembled)
		return err
	}); err != nil {
		return err
	}

	// Clean up upload dir.
	_ = os.RemoveAll(dir)
	return nil
}

func (s *Store) AbortUpload(_ context.Context, uploadID string) error {
	dir, err := s.uploadDir(uploadID)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

func (s *Store) GenerateChunkUploadURLs(_ context.Context, _ string, _ int, _ storage.SignOptions) ([]string, error) {
	return nil, storage.ErrNotSupported
}
