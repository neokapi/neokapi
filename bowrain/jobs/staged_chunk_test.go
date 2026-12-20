package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/neokapi/neokapi/bowrain/storage/staging"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// stagedKey is the key a push's chunk with this hash is staged under for the
// project, as the server's grant and proxied upload write it. For a project
// the store cannot read, which the worker refuses before it reads a chunk, it
// is the key of a project of no workspace.
func stagedKey(t *testing.T, ctx context.Context, deps *WorkerDeps, projectID, hash string) string {
	t.Helper()
	p, err := deps.ContentStore.GetProject(ctx, projectID)
	if err != nil || p == nil {
		return staging.ChunkKey("", projectID, hash)
	}
	return staging.ChunkKey(p.WorkspaceID, p.ID, hash)
}

// stageChunk stores a push chunk where the worker reads it: under the
// project's staging key for the chunk's hash.
func stageChunk(t *testing.T, ctx context.Context, deps *WorkerDeps, projectID string, data []byte) (*corestorage.BlobRef, error) {
	t.Helper()
	sum := sha256.Sum256(data)
	return deps.BlobStore.Upload(ctx, data, corestorage.UploadOptions{
		Key: stagedKey(t, ctx, deps, projectID, hex.EncodeToString(sum[:])),
	})
}
