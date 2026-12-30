// Package blobverify checks that a content-addressed blob holds the bytes its
// key names, and removes one that does not without disturbing a correct copy
// written meanwhile.
package blobverify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/core/storage"
)

// ErrBlobChanged is returned by a tagged delete when the object is no longer
// the one that was read: another write replaced it.
var ErrBlobChanged = errors.New("blob changed since it was read")

// ErrNotContentKey is returned for a key that is neither a lowercase SHA-256
// hex digest nor a staging key. No store is read or written for such a key.
var ErrNotContentKey = errors.New("key is not a sha256 digest")

// ErrContentMismatch is returned when a blob's bytes do not hash to its key.
var ErrContentMismatch = errors.New("blob content does not match its key")

// ChecksumUploader signs an upload URL that the object store accepts only for
// bytes whose SHA-256 is the digest the key names (staging.Digest). headers
// must be sent with the upload.
type ChecksumUploader interface {
	GenerateChecksumUploadURL(ctx context.Context, key string, opts storage.SignOptions) (url string, headers map[string]string, err error)
}

// StreamUploader stores what r holds under key, or returns ErrContentMismatch
// and stores nothing when the SHA-256 of it is not the digest the key names. A
// store that signs no upload URLs has it, so that uploads go through the server.
type StreamUploader interface {
	UploadStream(ctx context.Context, key string, r io.Reader) error
}

// TaggedStore reads a blob together with a tag naming that exact object, and
// deletes the blob only while it is still that object.
type TaggedStore interface {
	DownloadTagged(ctx context.Context, key string) (io.ReadCloser, string, error)
	DeleteTagged(ctx context.Context, key, tag string) error
}

// File is a file of a store, as List returns it.
type File struct {
	// Name is the name of the file in the bucket or the folder.
	Name string
	// Key is the key of the file. It is empty for a file that the store has under no key.
	Key    string
	Size   int64
	Stored time.Time
}

// Lister lists the files of a store. It reads names, sizes and dates, never the
// content of a file.
type Lister interface {
	List(ctx context.Context, each func(File) error) error
}

// IsContentKey reports whether key is a lowercase SHA-256 hex digest.
func IsContentKey(key string) bool {
	if len(key) != 2*sha256.Size {
		return false
	}
	for _, r := range key {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Verify reports whether a stored blob's bytes hash to the digest key names
// (staging.Digest: the key itself, or a staging key's digest), reading it as a
// stream. A missing blob is storage.ErrBlobNotFound. A mismatch is removed as
// Read removes it, and returns ErrContentMismatch.
func Verify(ctx context.Context, bs storage.BlobStore, key string) error {
	_, err := check(ctx, bs, key, false)
	return err
}

// Read returns a blob's bytes when they hash to the digest key names. When
// they do not, it removes that object, only if the store can delete it
// conditionally and no correct copy has replaced it since, and returns
// ErrContentMismatch. A store that cannot delete conditionally keeps the
// object: the caller refuses it, and nothing that could be a correct copy is
// removed.
func Read(ctx context.Context, bs storage.BlobStore, key string) ([]byte, error) {
	return check(ctx, bs, key, true)
}

func check(ctx context.Context, bs storage.BlobStore, key string, keep bool) ([]byte, error) {
	digest, ok := staging.Digest(key)
	if !ok {
		return nil, ErrNotContentKey
	}
	var (
		rc  io.ReadCloser
		tag string
		err error
	)
	tagged, canTag := bs.(TaggedStore)
	if canTag {
		rc, tag, err = tagged.DownloadTagged(ctx, key)
	} else {
		rc, err = bs.Download(ctx, key)
	}
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	var data []byte
	if keep {
		data, err = io.ReadAll(io.TeeReader(rc, h))
	} else {
		_, err = io.Copy(h, rc)
	}
	_ = rc.Close()
	if err != nil {
		return nil, err
	}
	if hex.EncodeToString(h.Sum(nil)) == digest {
		return data, nil
	}
	if canTag {
		// ErrBlobChanged means a correct copy landed after the read: leave it.
		if delErr := tagged.DeleteTagged(ctx, key, tag); delErr != nil && !errors.Is(delErr, ErrBlobChanged) {
			return nil, errors.Join(ErrContentMismatch, delErr)
		}
	}
	return nil, ErrContentMismatch
}
