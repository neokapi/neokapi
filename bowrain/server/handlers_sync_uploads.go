package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"sync"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// Presigned PUTs upload chunks directly to object storage. The object key is
// the project's staging key for the SHA-256 of the uploaded bytes
// (staging.ChunkKey), so a push sees only the chunks uploaded for its own
// workspace. Commit verifies each chunk against its declared hash and rejects
// a mismatch before applying content.

// HandleSyncPushUploads grants presigned PUTs for a set of content hashes, and
// says which of them the venue already holds.
//
// POST /sync/:ref/push/uploads  {"hashes": ["<sha256>", ...], "checksum": "sha256"}
//
//	→ {"urls": {"<sha256>": "<url>"}, "headers": {"<sha256>": {...}},
//	   "have": ["<sha256>"], "transport": "direct"}
//
// A direct URL is signed with the chunk's SHA-256, so the object store takes
// only the bytes the hash names, and only from a client that sends the headers
// returned beside it. A client says it does with "checksum": "sha256"; one that
// does not is told to proxy, and the server stores what it receives under the
// hash of those bytes.
//
// A hash already staged for the project's workspace gets no URL: the object
// is content-addressed, so re-uploading it would move the same content twice.
// A chunk staged for another workspace is not held for this one. Bytes stored under a key
// they do not hash to are found when the push is applied and removed then, so
// the next push uploads them again.
func (s *Server) HandleSyncPushUploads(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageFiles); err != nil {
		return err
	}
	if s.BlobStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "blob store not configured")
	}

	var req struct {
		Hashes   []string `json:"hashes"`
		Checksum string   `json:"checksum"`
	}
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if len(req.Hashes) > maxUploadURLsPerRequest {
		return apiErr(c, http.StatusBadRequest, "too many hashes in one request")
	}

	ctx := c.Request().Context()
	chunkKey, err := s.chunkKeys(c)
	if err != nil {
		return err
	}
	signer, canSign := s.BlobStore.(blobverify.ChecksumUploader)
	direct := canSign && req.Checksum == checksumSHA256
	keys := make([]string, len(req.Hashes))
	for i, hash := range req.Hashes {
		if !isContentHash(hash) {
			return apiErr(c, http.StatusBadRequest, "hash is not a sha256 digest: "+hash)
		}
		keys[i] = chunkKey(hash)
	}
	urls := map[string]string{}
	headers := map[string]map[string]string{}
	have := []string{}
	err = eachStored(ctx, s.BlobStore, keys, func(i int, stored bool, err error) error {
		hash := req.Hashes[i]
		if err == nil && stored {
			have = append(have, hash)
			return nil
		}
		if !direct {
			return nil
		}
		url, hdr, err := signer.GenerateChecksumUploadURL(ctx, keys[i], corestorage.SignOptions{})
		if err != nil {
			return answered(serverErr(c, err))
		}
		urls[hash] = url
		headers[hash] = hdr
		return nil
	})
	if err != nil {
		return err
	}

	if !direct {
		// A store with no presigning (the local filesystem backend of a
		// self-hosted deployment), or a client that cannot send the checksum
		// headers: the client proxies, which is what Transport distinguishes.
		return c.JSON(http.StatusOK, map[string]any{
			"transport": transportProxy,
			"urls":      map[string]string{},
			"have":      have,
		})
	}
	return c.JSON(http.StatusOK, map[string]any{
		"transport": transportDirect,
		"urls":      urls,
		"headers":   headers,
		"have":      have,
	})
}

// blobLookups is how many lookups in the blob store one request runs at a time. A
// lookup in object storage is a round trip, and a large push commits hundreds of chunks.
const blobLookups = 16

// eachStored calls fn for each key, in the order of keys, with whether blobs has it or
// the error of the lookup. An error of fn ends it, so a commit whose first chunk is
// missing costs blobLookups lookups at most, whatever the manifest lists.
func eachStored(ctx context.Context, blobs corestorage.BlobStore, keys []string, fn func(i int, stored bool, err error) error) error {
	i := 0
	for part := range slices.Chunk(keys, blobLookups) {
		stored, errs := make([]bool, len(part)), make([]error, len(part))
		var wg sync.WaitGroup
		for n, key := range part {
			wg.Go(func() { stored[n], errs[n] = blobs.Exists(ctx, key) })
		}
		wg.Wait()
		for n := range part {
			if err := fn(i, stored[n], errs[n]); err != nil {
				return err
			}
			i++
		}
	}
	return nil
}

// chunkKeys returns the staging key of each chunk hash for the request's
// project (staging.ChunkKey), from the project's workspace, so the grant, the
// proxied upload, the commit and the worker all name the same object. It
// answers 404 for a project the store does not hold, and returns errAnswered
// once it has written a response.
func (s *Server) chunkKeys(c *echo.Context) (func(hash string) string, error) {
	if s.ContentStore == nil {
		_ = apiErr(c, http.StatusServiceUnavailable, "store not configured")
		return nil, errAnswered
	}
	pid := c.Param("id")
	proj, err := s.ContentStore.GetProject(c.Request().Context(), pid)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = serverErr(c, err)
		return nil, errAnswered
	}
	if err != nil || proj == nil {
		_ = apiErr(c, http.StatusNotFound, "project not found")
		return nil, errAnswered
	}
	return func(hash string) string { return staging.ChunkKey(proj.WorkspaceID, proj.ID, hash) }, nil
}

// checksumSHA256 is the value a client sends to say it will send the checksum
// headers a signed upload URL comes with.
const checksumSHA256 = "sha256"

// maxUploadURLsPerRequest bounds one grant request. The client asks in windows
// so its own memory stays bounded; this keeps the server's answer bounded for
// the same reason, and keeps a presigning burst from one caller off the path of
// everyone else's interactive traffic.
const maxUploadURLsPerRequest = 256

// isContentHash reports whether a string is a lowercase hex SHA-256 digest.
//
// It is a guard on what a presigned URL can be minted FOR. The grant is scoped
// to one key, so the shape of the key is the scope: a caller that could name an
// arbitrary key would be handed a write to it.
func isContentHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// chunkTransport is how this deployment takes a push's chunks.
//
// It is answered by asking the blob store for a grant it will throw away
// rather than by type-switching on the backend. A store that can presign is one
// that answers; a directory cannot, and says so. The alternative — asserting
// for an interface — was how the previous generation of this decided, and it
// was wrong in exactly the case that mattered: s3blob deliberately does NOT
// implement ChunkedBlobStore, so the only path that could have gone direct was
// gated on a capability the production store does not claim.
func (s *Server) chunkTransport(ctx context.Context) string {
	if s.BlobStore == nil {
		return transportProxy
	}
	// A digest of nothing: a well-formed key that names no object, so a store
	// that presigns it grants a write nobody will ever perform.
	probe := sha256.Sum256(nil)
	if _, err := s.BlobStore.GenerateUploadURL(ctx, hex.EncodeToString(probe[:]), corestorage.SignOptions{}); err != nil {
		return transportProxy
	}
	return transportDirect
}

const (
	transportDirect = "direct"
	transportProxy  = "proxy"
)
