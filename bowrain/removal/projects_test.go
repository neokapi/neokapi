package removal

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/bowrain/store"
	corestorage "github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/venue"
)

// content is the content store of the server, which stores a row only for a file that is
// there.
func (w *world) content(t *testing.T) *store.PostgresStore {
	t.Helper()
	content, err := store.NewPostgresStoreFromDB(w.db)
	require.NoError(t, err)
	content.SetFileCheck(w.files.Exists)
	return content
}

// picture stores a file for a project.
func (w *world) picture(t *testing.T, project, content string) string {
	t.Helper()
	key := w.upload(t, content, "")
	require.NoError(t, w.content(t).StoreAsset(t.Context(), project, "main", &venue.Asset{BlobKey: key, MimeType: "image/png"}))
	return key
}

// push writes a push that did not finish, with one part.
func (w *world) push(t *testing.T, workspace, project, content string) (part, manifest string) {
	t.Helper()
	part = w.upload(t, content, staging.ChunkKey(workspace, project, w.key(t, content)))
	manifest = w.upload(t, fmt.Sprintf(`{"project_id": %q, "chunks": [{"hash": %q}]}`, project, w.key(t, content)), "")
	w.row(t, "translation_jobs", map[string]any{
		"id": "push-" + project, "workspace_id": workspace, "project_id": project, "status": "pending",
		"item_name": jobs.SyncPushItemName, "model": manifest,
	})
	w.row(t, "push_applies", map[string]any{"job_id": "push-" + project})
	return part, manifest
}

// projectState is where the deletion of a project is.
func (w *world) projectState(t *testing.T, id string) string {
	t.Helper()
	return w.text(t, `SELECT CASE WHEN finished_at IS NOT NULL THEN 'finished' WHEN emptied_at IS NOT NULL THEN 'empty' ELSE 'open' END
		|| ' ' || attempts || ' ' || cardinality(file_keys) FROM project_deletions WHERE project_id = $1`, id)
}

// dueAgain makes the deletions of projects due now.
func (w *world) dueAgain(t *testing.T) {
	t.Helper()
	w.exec(t, `UPDATE project_deletions SET next_attempt_at = $1`, time.Now())
	w.remover.Sweep(t.Context())
}

func TestTheFilesOfADeletedProject(t *testing.T) {
	w := newWorld(t)
	files := []string{w.picture(t, goneProject, "a picture"), w.upload(t, "the same in Norwegian", "")}
	require.NoError(t, w.content(t).StoreAssetVariant(t.Context(), goneProject, &venue.AssetVariant{
		AssetID: w.text(t, `SELECT id FROM assets`), Locale: "nb", BlobKey: files[1],
	}))
	part, manifest := w.push(t, goneID, goneProject, "blocks")
	files = append(files, part, manifest)

	require.NoError(t, w.content(t).DeleteProject(t.Context(), goneProject))
	require.Equal(t, "open 0 2", w.projectState(t, goneProject))
	w.remover.Sweep(t.Context())

	require.Equal(t, "empty 0 0", w.projectState(t, goneProject))
	for _, key := range files {
		assert.False(t, w.has(t, key), key)
	}
	assert.Zero(t, w.count(t, `SELECT count(*) FROM translation_jobs`))
	assert.Zero(t, w.count(t, `SELECT count(*) FROM push_applies`))

	// A job that was running writes a row after the deletion.
	w.row(t, "extraction_jobs", map[string]any{"project_id": goneProject})
	w.dueAgain(t)
	assert.Zero(t, w.count(t, `SELECT count(*) FROM extraction_jobs`))

	w.remover.now = func() time.Time { return time.Now().Add(settleFor) }
	w.dueAgain(t)
	assert.Equal(t, "finished 0 0", w.projectState(t, goneProject))
	assert.Equal(t, goneID, w.text(t, `SELECT workspace_id FROM project_deletions`))
}

// A file that somebody stores while the project is deleted goes with it.
func TestAFileIsStoredDuringTheDeletion(t *testing.T) {
	for name, statement := range map[string]string{
		"a new file":                     `INSERT INTO assets (id, project_id, stream, blob_key, mime_type) VALUES ('new', $1, 'main', $2, 'image/png')`,
		"a new version of a file":        `UPDATE assets SET blob_key = $2 WHERE project_id = $1`,
		"a new version for one language": `UPDATE asset_variants SET blob_key = $2 WHERE asset_id IN (SELECT id FROM assets WHERE project_id = $1)`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.picture(t, goneProject, "a picture")
			require.NoError(t, w.content(t).StoreAssetVariant(t.Context(), goneProject, &venue.AssetVariant{
				AssetID: w.text(t, `SELECT id FROM assets`), Locale: "nb", BlobKey: w.upload(t, "the same in Norwegian", ""),
			}))
			key := w.upload(t, "stored at the last moment", "")
			content := w.content(t)
			tx, err := w.db.BeginTx(t.Context(), nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(t.Context(), statement, goneProject, key)
			require.NoError(t, err)
			deleted := make(chan struct{})
			var answer error
			go func() {
				defer close(deleted)
				answer = content.DeleteProject(t.Context(), goneProject)
			}()
			w.locked(t, deleted)
			require.NoError(t, tx.Commit())
			<-deleted
			require.NoError(t, answer)

			w.remover.Sweep(t.Context())

			assert.False(t, w.has(t, key))
		})
	}
}

// A file is stored once for everybody who has the same content.
func TestAFileThatSomebodyElseHasStays(t *testing.T) {
	other := func(workspace string) func(t *testing.T, w *world, key string) {
		return func(t *testing.T, w *world, key string) {
			w.row(t, "projects", map[string]any{"id": "p-other", "workspace_id": workspace})
			require.NoError(t, w.content(t).StoreAsset(t.Context(), "p-other", "main", &venue.Asset{BlobKey: key}))
		}
	}
	for name, use := range map[string]func(t *testing.T, w *world, key string){
		"another project of the workspace": other(goneID),
		"a project of another workspace":   other(staysID),
		"a project that nobody claimed":    other(""),
		"a picture for one language": func(t *testing.T, w *world, key string) {
			w.picture(t, staysProject, "another picture")
			require.NoError(t, w.content(t).StoreAssetVariant(t.Context(), staysProject, &venue.AssetVariant{
				AssetID: w.text(t, `SELECT id FROM assets WHERE project_id = $1`, staysProject), Locale: "nb", BlobKey: key,
			}))
		},
		"a scan of uploads": func(t *testing.T, w *world, key string) {
			scans, err := jobs.NewContextScanJobStore(w.db)
			require.NoError(t, err)
			require.NoError(t, scans.CreateContextScanJob(t.Context(), &jobs.ContextScanJob{
				ID: "scan", WorkspaceID: goneID, WorkspaceSlug: goneKey, Request: fmt.Appendf(nil, `{"upload_keys": [%q]}`, key),
			}))
		},
	} {
		// The other use begins before the project is deleted, or between that and the look
		// of the worker.
		for _, first := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, first %t", name, first), func(t *testing.T) {
				w := newWorld(t)
				shared, own := w.picture(t, goneProject, "shared"), w.picture(t, goneProject, "own")
				if first {
					use(t, w, shared)
				}
				require.NoError(t, w.content(t).DeleteProject(t.Context(), goneProject))
				if !first {
					use(t, w, shared)
				}

				w.remover.Sweep(t.Context())

				require.Equal(t, "empty 0 0", w.projectState(t, goneProject))
				assert.True(t, w.has(t, shared))
				assert.False(t, w.has(t, own))
			})
		}
	}
}

// locked waits until somebody waits for a lock, or done is closed.
func (w *world) locked(t *testing.T, done <-chan struct{}) {
	assert.Eventually(t, func() bool {
		select {
		case <-done:
			return true
		default:
		}
		var waiting bool
		err := w.db.QueryRowContext(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting)
		return err == nil && waiting
	}, 30*time.Second, 10*time.Millisecond)
}

// A row for the file is written while the worker is about to delete it. The worker waits
// for the row, and the file stays.
func TestAFileGetsARowDuringItsDeletion(t *testing.T) {
	w := newWorld(t)
	key := w.picture(t, goneProject, "a picture")
	content := w.content(t)
	require.NoError(t, content.DeleteProject(t.Context(), goneProject))
	swept := make(chan struct{})
	content.SetFileCheck(func(ctx context.Context, key string) (bool, error) {
		there, err := w.files.Exists(ctx, key)
		go func() {
			defer close(swept)
			w.remover.Sweep(ctx)
		}()
		w.locked(t, swept)
		return there, err
	})

	require.NoError(t, content.StoreAsset(t.Context(), staysProject, "main", &venue.Asset{BlobKey: key}))
	<-swept

	assert.Equal(t, "empty 0 0", w.projectState(t, goneProject))
	assert.True(t, w.has(t, key), "the file has a row again")
}

// beforeDelete calls do before a file is deleted.
type beforeDelete struct {
	corestorage.BlobStore
	do func(key string) error
}

func (b *beforeDelete) Delete(ctx context.Context, key string) error {
	if err := b.do(key); err != nil {
		return err
	}
	return b.BlobStore.Delete(ctx, key)
}

// The worker deletes the file, and a row for it comes at that moment. The row waits, and
// is rejected. The file can be uploaded again.
func TestAFileIsDeletedBeforeItsNewRow(t *testing.T) {
	w := newWorld(t)
	key := w.picture(t, goneProject, "a picture")
	content := w.content(t)
	require.NoError(t, content.DeleteProject(t.Context(), goneProject))
	stored := make(chan struct{})
	var answer error
	w.remover.Files = &beforeDelete{w.files, func(string) error {
		go func() {
			defer close(stored)
			answer = content.StoreAsset(t.Context(), staysProject, "main", &venue.Asset{BlobKey: key})
		}()
		w.locked(t, stored)
		return nil
	}}

	w.remover.Sweep(t.Context())
	<-stored

	require.ErrorIs(t, answer, corestorage.ErrBlobNotFound)
	assert.False(t, w.has(t, key))
	assert.Zero(t, w.count(t, `SELECT count(*) FROM assets`))

	w.picture(t, staysProject, "a picture")
	w.dueAgain(t)
	assert.True(t, w.has(t, key), "the worker looks again, and the file stays")
}

// A scan begins to use an upload while the worker deletes the file. The scan waits, and
// reports the missing file when it runs.
func TestAScanWaitsForADeletion(t *testing.T) {
	w := newWorld(t)
	scans, err := jobs.NewContextScanJobStore(w.db)
	require.NoError(t, err)
	tx, err := w.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, storage.LockFile(t.Context(), tx, "a-key"))
	created := make(chan struct{})
	go func() {
		defer close(created)
		err = scans.CreateContextScanJob(t.Context(), &jobs.ContextScanJob{ID: "scan", WorkspaceID: staysID, Request: []byte(`{"upload_keys": ["a-key"]}`)})
	}()
	w.locked(t, created)
	assert.Zero(t, w.count(t, `SELECT count(*) FROM context_scan_jobs`))

	require.NoError(t, tx.Rollback())
	<-created
	require.NoError(t, err)
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM context_scan_jobs`))
}

// The parts of a push are stored for the workspace, or for the project when nobody has
// claimed it.
func TestAnUnfinishedPushOfADeletedProject(t *testing.T) {
	t.Run("nobody claimed it", func(t *testing.T) {
		w := newWorld(t)
		w.row(t, "projects", map[string]any{"id": "p-unclaimed", "workspace_id": ""})
		require.NoError(t, w.auth.CreateUnclaimedProject(t.Context(), "p-unclaimed", "a-token", "Docs", "en", "nb", time.Now().Add(-time.Minute)))
		part, manifest := w.push(t, "", "p-unclaimed", "blocks")
		picture := w.picture(t, "p-unclaimed", "a picture")
		others, _ := w.push(t, staysID, staysProject, "blocks")
		deleted, err := w.content(t).DeleteUnclaimedProject(t.Context(), "p-unclaimed")
		require.NoError(t, err)
		require.True(t, deleted)

		w.remover.Sweep(t.Context())

		assert.False(t, w.has(t, part) || w.has(t, manifest) || w.has(t, picture))
		assert.True(t, w.has(t, others), "the same blocks of another project")
	})
	t.Run("claimed after the push", func(t *testing.T) {
		w := newWorld(t)
		part, manifest := w.push(t, "", goneProject, "blocks")
		require.NoError(t, w.content(t).DeleteProject(t.Context(), goneProject))
		w.remover.Sweep(t.Context())
		assert.False(t, w.has(t, part) || w.has(t, manifest))
	})
	t.Run("another push of the workspace has the part", func(t *testing.T) {
		w := newWorld(t)
		part, manifest := w.push(t, goneID, goneProject, "blocks")
		w.row(t, "projects", map[string]any{"id": "p-other", "workspace_id": goneID})
		_, others := w.push(t, goneID, "p-other", "blocks")
		require.NoError(t, w.content(t).DeleteProject(t.Context(), goneProject))
		w.remover.Sweep(t.Context())
		assert.False(t, w.has(t, manifest))
		assert.True(t, w.has(t, part) && w.has(t, others))
		assert.Equal(t, "push-p-other", w.text(t, `SELECT string_agg(id, ' ') FROM translation_jobs`))

		require.NoError(t, w.content(t).DeleteProject(t.Context(), "p-other"))
		w.remover.Sweep(t.Context())
		assert.False(t, w.has(t, part) || w.has(t, others))
	})
}

func TestAFileThatCannotBeDeleted(t *testing.T) {
	w := newWorld(t)
	picture := w.picture(t, goneProject, "a picture")
	part, manifest := w.push(t, goneID, goneProject, "blocks")
	require.NoError(t, w.content(t).DeleteProject(t.Context(), goneProject))

	w.remover.Files = nil
	w.remover.Sweep(t.Context())
	require.Equal(t, "open 1 1", w.projectState(t, goneProject))

	for n, refused := range []string{part, manifest, picture} {
		w.remover.Files = &beforeDelete{w.files, func(key string) error {
			if key == refused {
				return errors.New("no answer")
			}
			return nil
		}}
		w.dueAgain(t)
		require.Equal(t, fmt.Sprintf("open %d 1", n+2), w.projectState(t, goneProject))
		assert.Contains(t, w.text(t, `SELECT last_error FROM project_deletions`), "no answer")
	}

	w.remover.Files = w.files
	w.dueAgain(t)
	assert.Equal(t, "empty 0 0", w.projectState(t, goneProject))
	assert.False(t, w.has(t, picture) || w.has(t, part) || w.has(t, manifest))
}

// A workspace and one of its projects are deleted at the same moment, and neither waits
// for the other.
func TestAProjectIsDeletedWithItsWorkspace(t *testing.T) {
	w := newWorld(t)
	files := w.everything(t, w.tenant(t, goneID))
	own, both := w.picture(t, goneProject, "only here"), w.picture(t, goneProject, "in both projects")
	w.row(t, "projects", map[string]any{"id": "p-other", "workspace_id": goneID})
	w.picture(t, "p-other", "in both projects")
	files = append(files, own, both)
	require.NoError(t, w.content(t).DeleteProject(t.Context(), goneProject))
	w.close(t)

	w.remover.Files = &beforeDelete{w.files, func(key string) error {
		if key == own {
			return errors.New("no answer")
		}
		return nil
	}}
	w.remover.Sweep(t.Context())
	require.Equal(t, "empty 0", w.state(t), "the workspace")
	require.Equal(t, "open 1", w.projectState(t, goneProject)[:6], "the project")

	w.remover.Files = w.files
	w.dueAgain(t)
	assert.Equal(t, "empty 0 0", w.projectState(t, goneProject))
	for _, key := range files {
		assert.False(t, w.has(t, key), key)
	}
}

// kapi.yaml keeps the id of a project, so a new one can have it. Its rows and its files
// stay, and its own deletion begins again.
func TestADeletedProjectIsMadeAgain(t *testing.T) {
	w := newWorld(t)
	old := w.picture(t, goneProject, "the old picture")
	require.NoError(t, w.content(t).DeleteProject(t.Context(), goneProject))
	w.exec(t, `INSERT INTO projects (id, name, workspace_id) VALUES ($1, 'Docs', $2)`, goneProject, staysID)
	of := tenant{id: staysID, key: staysKey, address: staysKey, project: goneProject}
	w.fill(t, of)
	files := append(w.keep(t, of), w.picture(t, goneProject, "a new picture"))
	before := w.contents(t)
	delete(before, "project_deletions")

	w.remover.Sweep(t.Context())

	require.Equal(t, "empty 0 0", w.projectState(t, goneProject))
	assert.False(t, w.has(t, old))
	assert.Empty(t, less(before, w.contents(t)))
	for _, key := range files {
		assert.True(t, w.has(t, key), key)
	}

	require.NoError(t, w.content(t).DeleteProject(t.Context(), goneProject))
	assert.Equal(t, staysID, w.text(t, `SELECT workspace_id FROM project_deletions`))
	require.Equal(t, "open 0", w.projectState(t, goneProject)[:6])
	w.remover.Sweep(t.Context())
	assert.False(t, w.has(t, w.key(t, "a new picture")))
}

// A new project gets the id and is deleted too, before the worker comes or while it deletes
// the files of the first one.
func TestAProjectIsDeletedTwice(t *testing.T) {
	for _, during := range []bool{false, true} {
		t.Run(fmt.Sprintf("during the work %t", during), func(t *testing.T) {
			w := newWorld(t)
			first := w.picture(t, goneProject, "a picture")
			require.NoError(t, w.content(t).DeleteProject(t.Context(), goneProject))
			var second string
			again := func() error {
				w.exec(t, `INSERT INTO projects (id, name, workspace_id) VALUES ($1, 'Docs', $2)`, goneProject, staysID)
				second = w.picture(t, goneProject, "a new picture")
				return w.content(t).DeleteProject(t.Context(), goneProject)
			}
			if during {
				w.remover.Files = &beforeDelete{w.files, func(key string) error {
					if key == first && second == "" {
						return again()
					}
					return nil
				}}
			} else {
				require.NoError(t, again())
			}

			w.remover.Sweep(t.Context())

			assert.Equal(t, "empty 0 0", w.projectState(t, goneProject))
			assert.False(t, w.has(t, first) || w.has(t, second))
		})
	}
}

func TestADeletionWithoutAProject(t *testing.T) {
	w := newWorld(t)
	w.everything(t, w.tenant(t, staysID))
	before := w.contents(t)
	w.row(t, "project_deletions", map[string]any{"project_id": "", "workspace_id": "", "requested_at": time.Now(), "next_attempt_at": time.Now()})
	w.remover.Sweep(t.Context())
	assert.Equal(t, "open 1 0", w.projectState(t, ""))
	assert.Empty(t, less(before, w.contents(t)))
}
