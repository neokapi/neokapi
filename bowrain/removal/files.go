package removal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/jobs"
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

// filesInUse lists which of the keys in $1 are in the rows of a workspace that
// exists, or of a project that nobody has claimed. A file is stored once for all
// workspaces that have the same content.
const filesInUse = `SELECT a.blob_key FROM assets a JOIN projects p ON p.id = a.project_id
	 WHERE a.blob_key = ANY($1) AND (p.workspace_id = '' OR EXISTS (SELECT 1 FROM workspaces w WHERE w.id = p.workspace_id))
	UNION
	SELECT v.blob_key FROM asset_variants v JOIN assets a ON a.id = v.asset_id JOIN projects p ON p.id = a.project_id
	 WHERE v.blob_key = ANY($1) AND (p.workspace_id = '' OR EXISTS (SELECT 1 FROM workspaces w WHERE w.id = p.workspace_id))
	UNION
	SELECT k.key FROM context_scan_jobs j
	 CROSS JOIN LATERAL jsonb_array_elements_text(
	   CASE WHEN jsonb_typeof(j.request->'upload_keys') = 'array' THEN j.request->'upload_keys' ELSE '[]' END) AS k(key)
	 WHERE k.key = ANY($1) AND EXISTS (SELECT 1 FROM workspaces w WHERE w.id = j.workspace_id OR (j.workspace_id = '' AND w.slug = j.workspace_slug))`

// deleteFiles deletes the files of the workspace, except those that another
// workspace has too. It runs before the rows with their keys are deleted.
//
// A file that another workspace adds at the same moment is safe: the server reads
// it again before it stores the row for it (verifyStoredBlob), and the sender
// uploads it again when it is gone.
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
			return errors.New("the workspace has files, and this worker has no file store")
		}
		// A push that is not finished has more files than its manifest, and their
		// keys are only in the manifest.
		if last == "" {
			if err := r.deletePushes(ctx, d); err != nil {
				return err
			}
		}
		used, err := r.strings(ctx, filesInUse, keys)
		if err != nil {
			return fmt.Errorf("look for files that are still used: %w", err)
		}
		if err := r.renew(ctx, d); err != nil {
			return err
		}
		if err := r.deleteFilesBut(ctx, keys, used); err != nil {
			return err
		}
		last = keys[len(keys)-1]
	}
}

// deletePushes deletes the parts of the pushes that are not finished.
func (r *Remover) deletePushes(ctx context.Context, d *auth.WorkspaceDeletion) error {
	query, args, err := bind(`SELECT project_id, model FROM translation_jobs WHERE model <> '' AND `+pushOfWorkspace, d)
	if err != nil {
		return err
	}
	rows, err := r.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("list the pushes of a deleted workspace: %w", err)
	}
	defer rows.Close()
	type push struct{ project, manifest string }
	var pushes []push
	for rows.Next() {
		var p push
		if err := rows.Scan(&p.project, &p.manifest); err != nil {
			return fmt.Errorf("list the pushes of a deleted workspace: %w", err)
		}
		pushes = append(pushes, p)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list the pushes of a deleted workspace: %w", err)
	}
	for i, p := range pushes {
		if i%filePage == 0 {
			if err := r.renew(ctx, d); err != nil {
				return err
			}
		}
		chunks, err := r.chunksOf(ctx, p.manifest)
		if err != nil {
			return err
		}
		parts := make([]string, len(chunks))
		for n, digest := range chunks {
			parts[n] = staging.ChunkKey(d.WorkspaceID, p.project, digest)
		}
		if err := r.deleteFilesBut(ctx, parts, nil); err != nil {
			return err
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

// deleteFilesBut deletes files, except the ones to keep. A file that is gone
// already is no error.
func (r *Remover) deleteFilesBut(ctx context.Context, keys, keep []string) error {
	kept := make(map[string]bool, len(keep))
	for _, key := range keep {
		kept[key] = true
	}
	for _, key := range keys {
		// There is no file with a key of another form.
		if _, ok := staging.Digest(key); !ok || kept[key] {
			continue
		}
		err := r.Files.Delete(ctx, key)
		if err == nil {
			continue
		}
		if there, lookErr := r.Files.Exists(ctx, key); lookErr == nil && !there {
			continue
		}
		return fmt.Errorf("delete a file: %w", err)
	}
	return nil
}
