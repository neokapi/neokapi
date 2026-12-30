package removal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// filePage is the number of files looked up at once.
const filePage = 500

// filesOfWorkspace lists the keys of the files in the rows of a workspace: the
// files and pictures of its projects, what was uploaded for a scan, and the
// manifest of a push that is not finished.
const filesOfWorkspace = `SELECT DISTINCT key FROM (
	SELECT blob_key AS key FROM assets WHERE project_id = ANY({projects})
	UNION ALL
	SELECT v.blob_key FROM asset_variants v JOIN assets a ON a.id = v.asset_id WHERE a.project_id = ANY({projects})
	UNION ALL
	SELECT jsonb_array_elements_text(request->'upload_keys') FROM context_scan_jobs
	 WHERE (` + byID + ` OR ` + byAddress + `) AND jsonb_typeof(request->'upload_keys') = 'array'
	UNION ALL
	SELECT model FROM translation_jobs WHERE ` + pushOfWorkspace + `) f
	WHERE key <> ''`

const pushOfWorkspace = `item_name = '` + jobs.SyncPushItemName + `' AND (` + byID + ` OR ` + ofProject + `)`

// fileInUse reports whether the key $1 is in a row of a workspace that exists, or of a
// project that nobody has claimed. A file is stored once for everybody who has the same
// content.
const fileInUse = `SELECT EXISTS (SELECT 1 FROM assets a JOIN projects p ON p.id = a.project_id
	 WHERE a.blob_key = $1 AND ` + projectInUse + `)
	OR EXISTS (SELECT 1 FROM asset_variants v JOIN assets a ON a.id = v.asset_id JOIN projects p ON p.id = a.project_id
	 WHERE v.blob_key = $1 AND ` + projectInUse + `)
	OR EXISTS (SELECT 1 FROM context_scan_jobs j
	 JOIN workspaces w ON w.id = j.workspace_id OR (j.workspace_id = '' AND w.slug = j.workspace_slug)
	 WHERE j.request->'upload_keys' ? $1)`

const projectInUse = `(p.workspace_id = '' OR EXISTS (SELECT 1 FROM workspaces w WHERE w.id = p.workspace_id))`

// deleteFiles deletes the files of the workspace, except those that somebody else has
// too. It runs before the rows with their keys are deleted.
func (r *Remover) deleteFiles(ctx context.Context, d *auth.WorkspaceDeletion) error {
	query, args, err := bind(filesOfWorkspace, d)
	if err != nil {
		return err
	}
	next := fmt.Sprintf("%s AND key > $%d ORDER BY key LIMIT %d", query, len(args)+1, filePage)
	last := ""
	for {
		keys, err := r.strings(ctx, next, append(slices.Clip(args), last)...)
		if err != nil {
			return fmt.Errorf("list the files of a deleted workspace: %w", err)
		}
		if len(keys) == 0 {
			return nil
		}
		if r.Files == nil {
			return errNoFileStore
		}
		// A push that is not finished has more files than its manifest, and their
		// keys are only in the manifest.
		if last == "" {
			if err := r.deletePushes(ctx, d); err != nil {
				return err
			}
		}
		if err := r.renew(ctx, d); err != nil {
			return err
		}
		if err := r.deleteUnused(ctx, keys); err != nil {
			return err
		}
		last = keys[len(keys)-1]
	}
}

var errNoFileStore = errors.New("there are files to delete, and this worker has no file store")

// deletePushes deletes the parts of the pushes that are not finished.
func (r *Remover) deletePushes(ctx context.Context, d *auth.WorkspaceDeletion) error {
	query, args, err := bind(`SELECT project_id, model FROM translation_jobs WHERE model <> '' AND `+pushOfWorkspace, d)
	if err != nil {
		return err
	}
	pushes, err := r.pairs(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("list the pushes of a deleted workspace: %w", err)
	}
	for i, push := range pushes {
		project, manifest := push[0], push[1]
		if i%filePage == 0 {
			if err := r.renew(ctx, d); err != nil {
				return err
			}
		}
		chunks, err := r.chunksOf(ctx, manifest)
		if err != nil {
			return err
		}
		for _, digest := range chunks {
			if err := r.deleteFile(ctx, staging.ChunkKey(d.WorkspaceID, project, digest)); err != nil {
				return err
			}
		}
	}
	return nil
}

// chunksOf returns the digests in the manifest of a push. The manifest of a push
// that was finished is gone, and its parts with it.
func (r *Remover) chunksOf(ctx context.Context, manifest string) ([]string, error) {
	if _, ok := staging.Digest(manifest); !ok {
		return nil, nil
	}
	file, err := r.Files.Download(ctx, manifest)
	if errors.Is(err, corestorage.ErrBlobNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the manifest of a push: %w", err)
	}
	defer file.Close()
	raw, err := io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("read the manifest of a push: %w", err)
	}
	return jobs.PushChunks(raw), nil
}

// deleteUnused deletes the files that nobody uses any more. Nobody starts to use a file
// between the look and its deletion (storage.LockFile).
func (r *Remover) deleteUnused(ctx context.Context, keys []string) error {
	for _, key := range keys {
		if err := r.deleteIfUnused(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

func (r *Remover) deleteIfUnused(ctx context.Context, key string) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := storage.LockFile(ctx, tx, key); err != nil {
		return err
	}
	var used bool
	if err := tx.QueryRowContext(ctx, fileInUse, key).Scan(&used); err != nil {
		return fmt.Errorf("look whether a file is still used: %w", err)
	}
	if used {
		return nil
	}
	return r.deleteFile(ctx, key)
}

// deleteFile deletes a file. One that is gone already is no error.
func (r *Remover) deleteFile(ctx context.Context, key string) error {
	// There is no file with a key of another form.
	if _, ok := staging.Digest(key); !ok {
		return nil
	}
	err := r.Files.Delete(ctx, key)
	if err == nil {
		return nil
	}
	if there, lookErr := r.Files.Exists(ctx, key); lookErr == nil && !there {
		return nil
	}
	return fmt.Errorf("delete a file: %w", err)
}
