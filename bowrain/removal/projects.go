package removal

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/fileuse"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/bowrain/store"
)

// The server deletes a project with its rows in one transaction, and records which files
// it had (store.PostgresStore.DeleteProject). This deletes the files, the pushes that did
// not finish, and what a job that was running then has written since.
//
// A project does not wait for the deletion of its workspace, and the workspace does not
// wait for it: either one finds what the other has left.

var projectDeletions = storage.Deletions{
	Table: "project_deletions", Key: "project_id", Noun: "project", Erase: `file_keys = '{}'`,
}

// projectDeletion is a deleted project. A new project can have its id.
type projectDeletion struct {
	id string
	// workspace is empty for a project that nobody claimed.
	workspace   string
	requestedAt time.Time
	files       []string
}

// errAgain is returned when a new project got the id and was deleted too, while the worker
// was at the files of the first one. The record has the files of both.
var errAgain = errors.New("the project was deleted again")

func (r *Remover) nextProject(ctx context.Context) (*work, error) {
	var d projectDeletion
	var files string
	w := &work{
		what:  "project",
		steps: func(ctx context.Context) error { return r.removeProject(ctx, d) },
		hold: func(ctx context.Context, id string, hold time.Duration) error {
			return projectDeletions.Hold(ctx, r.DB, id, hold)
		},
		retry: func(ctx context.Context, id string, cause error, wait time.Duration) error {
			return projectDeletions.Retry(ctx, r.DB, id, cause, wait)
		},
		repeat: func(ctx context.Context, id string, wait time.Duration) error {
			return projectDeletions.Repeat(ctx, r.DB, id, wait)
		},
		finish: func(ctx context.Context, id string) error { return projectDeletions.Finish(ctx, r.DB, id) },
	}
	err := projectDeletions.Next(ctx, r.DB, hold,
		`project_id, workspace_id, array_to_json(file_keys)::text, requested_at, emptied_at, attempts`).
		Scan(&d.id, &d.workspace, &files, &d.requestedAt, &w.emptiedAt, &w.attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(files), &d.files)
	}
	if err != nil {
		return nil, fmt.Errorf("read the next deleted project: %w", err)
	}
	w.id, w.requestedAt = d.id, d.requestedAt
	return w, nil
}

func (r *Remover) removeProject(ctx context.Context, d projectDeletion) error {
	if d.id == "" {
		return errors.New("the deletion has no id of a project")
	}
	if err := r.deletePushesOf(ctx, d); err != nil {
		return err
	}
	if len(d.files) > 0 && r.Files == nil {
		return errNoFileStore
	}
	for keys := range slices.Chunk(d.files, filePage) {
		if err := projectDeletions.Hold(ctx, r.DB, d.id, hold); err != nil {
			return err
		}
		if err := r.deleteUnused(ctx, keys); err != nil {
			return err
		}
	}
	// Somebody can store a file with the same content again from now on.
	res, err := r.DB.ExecContext(ctx,
		`UPDATE project_deletions SET file_keys = '{}' WHERE project_id = $1 AND requested_at = $2`, d.id, d.requestedAt)
	if err != nil {
		return fmt.Errorf("record that the files are deleted: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return cmp.Or(err, errAgain)
	}
	return r.inTx(ctx, func(tx *sql.Tx) error { return store.DeleteProjectRows(ctx, tx, d.id) })
}

const (
	// pushesOfProject are the pushes of a deleted project, and none of a new one with its
	// id.
	pushesOfProject = `SELECT id, model FROM translation_jobs WHERE project_id = $1 AND item_name = '` + jobs.SyncPushItemName + `'` +
		` AND model <> '' AND NOT EXISTS (SELECT 1 FROM projects WHERE projects.id = $1)`
	// openPushes are the manifests of the pushes of a workspace that are not finished.
	openPushes = `SELECT DISTINCT j.model FROM translation_jobs j JOIN projects p ON p.id = j.project_id` +
		` WHERE p.workspace_id = $1 AND j.item_name = '` + jobs.SyncPushItemName + `' AND j.model <> '' AND j.status <> 'completed'`
)

// deletePushesOf deletes the pushes of the project that did not finish, each with its
// parts and its manifest.
func (r *Remover) deletePushesOf(ctx context.Context, d projectDeletion) error {
	pushes, err := r.pairs(ctx, pushesOfProject, d.id)
	if err != nil {
		return fmt.Errorf("list the pushes of a deleted project: %w", err)
	}
	if len(pushes) == 0 {
		return nil
	}
	if r.Files == nil {
		return errNoFileStore
	}
	// The projects of a workspace share the parts with the same content.
	used := map[string]bool{}
	if d.workspace != "" {
		manifests, err := r.strings(ctx, openPushes, d.workspace)
		if err != nil {
			return fmt.Errorf("list the pushes of a workspace: %w", err)
		}
		for _, manifest := range manifests {
			chunks, err := r.chunksOf(ctx, manifest)
			if err != nil {
				return err
			}
			for _, digest := range chunks {
				used[digest] = true
			}
		}
	}
	for _, push := range pushes {
		id, manifest := push[0], push[1]
		if err := projectDeletions.Hold(ctx, r.DB, d.id, hold); err != nil {
			return err
		}
		chunks, err := r.chunksOf(ctx, manifest)
		if err != nil {
			return err
		}
		for _, digest := range chunks {
			// A push that began before the project was claimed has its parts there.
			keys := []string{staging.ChunkKey("", d.id, digest)}
			if d.workspace != "" && !used[digest] {
				keys = append(keys, staging.ChunkKey(d.workspace, d.id, digest))
			}
			for _, key := range keys {
				if err := fileuse.Delete(ctx, r.Files, key); err != nil {
					return err
				}
			}
		}
		if err := r.deleteIfUnused(ctx, manifest); err != nil {
			return err
		}
		if err := r.inTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM push_applies WHERE job_id = $1`, id); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM translation_jobs WHERE id = $1`, id)
			return err
		}); err != nil {
			return fmt.Errorf("delete a push of a deleted project: %w", err)
		}
	}
	return nil
}
