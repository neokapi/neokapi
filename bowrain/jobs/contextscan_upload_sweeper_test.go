package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/localblob"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// scanUploads is a workspace with scans, and the store with their uploads.
type scanUploads struct {
	db      *storage.PgDB
	store   ContextScanJobStore
	files   *uploadFiles
	sweeper *ContextScanUploadSweeper
}

// uploadFiles is a file store in which the deletion of a missing file is an error, and in
// which the files in broken can't be deleted.
type uploadFiles struct {
	corestorage.BlobStore
	broken map[string]bool
}

func (f *uploadFiles) Delete(ctx context.Context, key string) error {
	if f.broken[key] {
		return errors.New("the store does not respond")
	}
	if there, err := f.Exists(ctx, key); err != nil || !there {
		return errors.Join(corestorage.ErrBlobNotFound, err)
	}
	return f.BlobStore.Delete(ctx, key)
}

func newScanUploads(t *testing.T) *scanUploads {
	t.Helper()
	db := pgtest.NewTestDB(t)
	store, err := NewContextScanJobStore(db)
	require.NoError(t, err)
	local, err := localblob.New(t.TempDir())
	require.NoError(t, err)
	u := &scanUploads{db: db, store: store, files: &uploadFiles{BlobStore: local, broken: map[string]bool{}}}
	u.sweeper = NewContextScanUploadSweeper(store, u.files, 0, 0)
	u.exec(t, `INSERT INTO workspaces (id, name, slug) VALUES ('ws-1', 'Fernwell', 'fernwell')`)
	u.exec(t, `INSERT INTO projects (id, name, workspace_id) VALUES ('prj-1', 'Docs', 'ws-1')`)
	return u
}

func (u *scanUploads) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := u.db.ExecContext(t.Context(), query, args...)
	require.NoError(t, err, query)
}

func (u *scanUploads) upload(t *testing.T, content string) string {
	t.Helper()
	ref, err := u.files.Upload(t.Context(), []byte(content), corestorage.UploadOptions{})
	require.NoError(t, err)
	return ref.Key
}

func (u *scanUploads) has(t *testing.T, key string) bool {
	t.Helper()
	there, err := u.files.Exists(t.Context(), key)
	require.NoError(t, err)
	return there
}

// scan stores a scan that finished so long ago.
func (u *scanUploads) scan(t *testing.T, id string, ago time.Duration, keys ...string) {
	t.Helper()
	request, err := json.Marshal(ContextScanRequest{PasteText: "We grow herbs.", UploadKeys: keys})
	require.NoError(t, err)
	require.NoError(t, u.store.CreateContextScanJob(t.Context(),
		&ContextScanJob{ID: id, WorkspaceID: "ws-1", WorkspaceSlug: "fernwell", Request: request}))
	require.NoError(t, u.store.UpdateContextScanJobStatus(t.Context(), id, ContextScanStatusCompleted, ""))
	u.exec(t, `UPDATE context_scan_jobs SET updated_at = now() - make_interval(secs => $2) WHERE id = $1`, id, ago.Seconds())
}

// request is the stored request of a scan.
func (u *scanUploads) request(t *testing.T, id string) ContextScanRequest {
	t.Helper()
	job, err := u.store.GetContextScanJob(t.Context(), id)
	require.NoError(t, err)
	var request ContextScanRequest
	require.NoError(t, json.Unmarshal(job.Request, &request))
	return request
}

func (u *scanUploads) sweep(t *testing.T) (scans, files int) {
	t.Helper()
	scans, files, err := u.sweeper.sweepOnce(t.Context())
	require.NoError(t, err)
	return scans, files
}

// waiting blocks until so many transactions wait for the lock on a file.
func (u *scanUploads) waiting(t *testing.T, want int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var n int
		err := u.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_locks
			WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&n)
		return err == nil && n == want
	}, 20*time.Second, 10*time.Millisecond)
}

const expired = 8 * 24 * time.Hour

func TestTheUploadsOfAnExpiredScanAreDeleted(t *testing.T) {
	u := newScanUploads(t)
	first, second, other := u.upload(t, "a guide"), u.upload(t, "a price list"), u.upload(t, "of nobody's scan")
	u.scan(t, "scan-1", expired, second, first, first)

	scans, files := u.sweep(t)
	assert.Equal(t, 1, scans)
	assert.Equal(t, 2, files)
	assert.False(t, u.has(t, first))
	assert.False(t, u.has(t, second))
	assert.True(t, u.has(t, other), "only the files of the scan are deleted")
	assert.Empty(t, u.request(t, "scan-1").UploadKeys)
	assert.Equal(t, "We grow herbs.", u.request(t, "scan-1").PasteText, "the rest of the request stays")

	scans, _ = u.sweep(t)
	assert.Zero(t, scans, "the scan is done")
}

func TestAnUploadThatIsStillUsedStays(t *testing.T) {
	uses := map[string]func(t *testing.T, u *scanUploads, key string){
		"another scan": func(t *testing.T, u *scanUploads, key string) {
			u.scan(t, "scan-2", time.Hour, key)
		},
		"a picture": func(t *testing.T, u *scanUploads, key string) {
			u.exec(t, `INSERT INTO assets (id, project_id, mime_type, blob_key) VALUES ('a-1', 'prj-1', 'image/png', $1)`, key)
		},
		"a picture for a language": func(t *testing.T, u *scanUploads, key string) {
			u.exec(t, `INSERT INTO assets (id, project_id, mime_type, blob_key) VALUES ('a-1', 'prj-1', 'image/png', 'another')`)
			u.exec(t, `INSERT INTO asset_variants (asset_id, locale, blob_key) VALUES ('a-1', 'nb', $1)`, key)
		},
	}
	for name, use := range uses {
		t.Run(name, func(t *testing.T) {
			u := newScanUploads(t)
			shared, own := u.upload(t, "a guide"), u.upload(t, "a price list")
			u.scan(t, "scan-1", expired, shared, own)
			use(t, u, shared)

			scans, files := u.sweep(t)
			assert.Equal(t, 1, scans)
			assert.Equal(t, 1, files)
			assert.True(t, u.has(t, shared), "somebody still uses it")
			assert.False(t, u.has(t, own))
			assert.Empty(t, u.request(t, "scan-1").UploadKeys, "the expired scan doesn't use it any more")
		})
	}
}

func TestTheLastOfTwoScansDeletesTheUpload(t *testing.T) {
	u := newScanUploads(t)
	shared := u.upload(t, "a guide")
	u.scan(t, "scan-1", expired, shared)
	u.scan(t, "scan-2", time.Hour, shared)
	u.sweep(t)
	require.True(t, u.has(t, shared))
	assert.Equal(t, []string{shared}, u.request(t, "scan-2").UploadKeys)

	u.exec(t, `UPDATE context_scan_jobs SET updated_at = now() - interval '8 days' WHERE id = 'scan-2'`)
	u.sweep(t)
	assert.False(t, u.has(t, shared))
}

// Two workers each delete the uploads of one scan at the same moment. The file has to go,
// although each scan is a use of it for the other one.
func TestTwoScansWithTheSameUploadExpireTogether(t *testing.T) {
	u := newScanUploads(t)
	shared := u.upload(t, "a guide")
	u.scan(t, "scan-1", expired, shared)
	u.scan(t, "scan-2", expired, shared)

	hold, err := u.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = hold.Rollback() }()
	require.NoError(t, storage.LockFile(t.Context(), hold, shared))
	done := make(chan error, 2)
	for _, id := range []string{"scan-1", "scan-2"} {
		go func() {
			_, err := u.store.DeleteContextScanUploads(t.Context(), id, u.files)
			done <- err
		}()
	}
	u.waiting(t, 2)
	require.NoError(t, hold.Rollback())
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	assert.False(t, u.has(t, shared))
}

// Somebody starts a scan with the same upload while the worker is about to delete it.
func TestAScanThatStartsKeepsTheUpload(t *testing.T) {
	u := newScanUploads(t)
	shared := u.upload(t, "a guide")
	u.scan(t, "scan-1", expired, shared)

	start, err := u.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = start.Rollback() }()
	require.NoError(t, storage.UseFiles(t.Context(), start, shared))
	done := make(chan error, 1)
	go func() {
		_, err := u.store.DeleteContextScanUploads(t.Context(), "scan-1", u.files)
		done <- err
	}()
	u.waiting(t, 1)
	_, err = start.ExecContext(t.Context(), `INSERT INTO context_scan_jobs (id, workspace_id, workspace_slug, status, request)
		VALUES ('scan-2', 'ws-1', 'fernwell', 'queued', jsonb_build_object('upload_keys', jsonb_build_array($1::text)))`, shared)
	require.NoError(t, err)
	require.NoError(t, start.Commit())
	require.NoError(t, <-done)
	assert.True(t, u.has(t, shared))
}

func TestAScanKeepsItsUploadsWhenOneCannotBeDeleted(t *testing.T) {
	u := newScanUploads(t)
	first, broken, other := u.upload(t, "a guide"), u.upload(t, "a price list"), u.upload(t, "a letter")
	u.scan(t, "scan-1", expired, first, broken)
	u.scan(t, "scan-2", expired, other)
	u.files.broken[broken] = true

	scans, files := u.sweep(t)
	assert.Equal(t, 1, scans)
	assert.Equal(t, 1, files)
	assert.False(t, u.has(t, other), "the scan after it is done all the same")
	assert.Equal(t, []string{first, broken}, u.request(t, "scan-1").UploadKeys, "the next sweep needs the keys")

	delete(u.files.broken, broken)
	scans, _ = u.sweep(t)
	assert.Equal(t, 1, scans, "a file that is gone already does not stop the sweep")
	assert.False(t, u.has(t, first))
	assert.False(t, u.has(t, broken))
	assert.Empty(t, u.request(t, "scan-1").UploadKeys)
}

func TestAMissingUploadDoesNotStopTheSweep(t *testing.T) {
	u := newScanUploads(t)
	sum := sha256.Sum256([]byte("never stored"))
	u.scan(t, "scan-1", expired, hex.EncodeToString(sum[:]), "not a key")

	scans, _ := u.sweep(t)
	assert.Equal(t, 1, scans)
	assert.Empty(t, u.request(t, "scan-1").UploadKeys)
}
