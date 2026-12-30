// Package fileuse has the query for the rows that use a file of the file store, and
// deletes a file when no row uses it.
package fileuse

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// inUse reports whether the key $1 is in a row of a workspace that exists, or of a
// project that nobody has claimed. A file is stored once for everybody who has the same
// content.
const inUse = `SELECT EXISTS (SELECT 1 FROM assets a JOIN projects p ON p.id = a.project_id
	 WHERE a.blob_key = $1 AND ` + projectInUse + `)
	OR EXISTS (SELECT 1 FROM asset_variants v JOIN assets a ON a.id = v.asset_id JOIN projects p ON p.id = a.project_id
	 WHERE v.blob_key = $1 AND ` + projectInUse + `)
	OR EXISTS (SELECT 1 FROM context_scan_jobs j
	 JOIN workspaces w ON w.id = j.workspace_id OR (j.workspace_id = '' AND w.slug = j.workspace_slug)
	 WHERE j.request->'upload_keys' ? $1)`

const projectInUse = `(p.workspace_id = '' OR EXISTS (SELECT 1 FROM workspaces w WHERE w.id = p.workspace_id))`

// Tx is the part of a transaction that DeleteUnused needs.
type Tx interface {
	storage.Execer
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// DeleteUnused deletes the file with the key, unless a row uses it, and reports whether
// the file is gone. From the look until tx ends, nobody starts to use the file
// (storage.LockFile). A caller that ends a use of its own removes its row or its key in
// the same transaction first. A caller with several keys passes them in ascending order.
func DeleteUnused(ctx context.Context, tx Tx, files corestorage.BlobStore, key string) (gone bool, err error) {
	if err := storage.LockFile(ctx, tx, key); err != nil {
		return false, err
	}
	var used bool
	if err := tx.QueryRowContext(ctx, inUse, key).Scan(&used); err != nil {
		return false, fmt.Errorf("look whether a file is still used: %w", err)
	}
	if used {
		return false, nil
	}
	if err := Delete(ctx, files, key); err != nil {
		return false, err
	}
	return true, nil
}

// Delete deletes a file. One that is gone already is no error.
func Delete(ctx context.Context, files corestorage.BlobStore, key string) error {
	// There is no file with a key of another form.
	if _, ok := staging.Digest(key); !ok {
		return nil
	}
	err := files.Delete(ctx, key)
	if err == nil {
		return nil
	}
	if there, lookErr := files.Exists(ctx, key); lookErr == nil && !there {
		return nil
	}
	return fmt.Errorf("delete a file: %w", err)
}
