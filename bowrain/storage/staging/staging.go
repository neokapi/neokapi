// Package staging names the blobs a push stages before it is committed.
//
// A push's chunks are stored under a key of the project's owner,
// staging/<owner>/<sha256>, where <owner> is derived from the project's
// workspace (or from the project, for a project of no workspace). A grant,
// a proxied upload, the commit's check and the worker that applies and then
// deletes the chunks all build the key with ChunkKey, so each sees only the
// chunks its own owner uploaded.
package staging

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Prefix begins every staging key.
const Prefix = "staging/"

// ownerLen is the length of the owner component: hex of the first 16 bytes
// of a SHA-256.
const ownerLen = 32

// digestLen is the length of a SHA-256 hex digest.
const digestLen = 2 * sha256.Size

// Owner is the owner component of a project's staging keys: derived from the
// workspace id, or from the project id when the project has no workspace.
func Owner(workspaceID, projectID string) string {
	name := "workspace:" + workspaceID
	if workspaceID == "" {
		name = "project:" + projectID
	}
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])[:ownerLen]
}

// ChunkKey is the key a chunk with the given SHA-256 hex digest is staged
// under for a project.
func ChunkKey(workspaceID, projectID, digest string) string {
	return Prefix + Owner(workspaceID, projectID) + "/" + digest
}

// Parse splits a staging key into its owner and digest. It accepts exactly
// staging/<32 lowercase hex>/<64 lowercase hex>.
func Parse(key string) (owner, digest string, ok bool) {
	rest, found := strings.CutPrefix(key, Prefix)
	if !found || len(rest) != ownerLen+1+digestLen || rest[ownerLen] != '/' {
		return "", "", false
	}
	owner, digest = rest[:ownerLen], rest[ownerLen+1:]
	if !isLowerHex(owner) || !isLowerHex(digest) {
		return "", "", false
	}
	return owner, digest, true
}

// Digest is the SHA-256 hex digest a key names: the key itself for a
// content-addressed key, the last component of a staging key. ok is false
// for any other key.
func Digest(key string) (string, bool) {
	if len(key) == digestLen && isLowerHex(key) {
		return key, true
	}
	if _, digest, ok := Parse(key); ok {
		return digest, true
	}
	return "", false
}

func isLowerHex(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
