package fileuse_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/migrations"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
	"github.com/neokapi/neokapi/bowrain/storage/fileuse"
	"github.com/neokapi/neokapi/bowrain/storage/localblob"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

func TestMain(m *testing.M) {
	pgtest.UseTemplate(func(db *storage.PgDB) error { return migrations.Apply(db, nil) })
	os.Exit(m.Run())
}

var (
	november = time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	december = time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	limit    = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
)

// disk is a database and a file store with a workspace, a project of it, and a project
// that nobody has claimed.
type disk struct {
	db    *storage.PgDB
	root  string
	files *localblob.Store
}

func newDisk(t *testing.T) *disk {
	t.Helper()
	root := t.TempDir()
	files, err := localblob.New(root)
	require.NoError(t, err)
	d := &disk{db: pgtest.NewTestDB(t), root: root, files: files}
	d.exec(t, `INSERT INTO workspaces (id, name, slug) VALUES ('ws-1', 'Fernwell', 'fernwell'), ('ws-2', 'Oakham', 'oakham')`)
	d.exec(t, `INSERT INTO projects (id, name, workspace_id) VALUES ('prj-1', 'Docs', 'ws-1'), ('prj-2', 'Site', 'ws-2'), ('prj-0', 'Trial', '')`)
	return d
}

func (d *disk) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := d.db.ExecContext(t.Context(), query, args...)
	require.NoError(t, err, query)
}

func digest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// store stores the content, under key or under its digest, as if it was stored then.
func (d *disk) store(t *testing.T, content, key string, then time.Time) string {
	t.Helper()
	ref, err := d.files.Upload(t.Context(), []byte(content), corestorage.UploadOptions{Key: key})
	require.NoError(t, err)
	name := ref.Key
	if key == "" {
		name = filepath.Join(ref.Key[:2], ref.Key[2:4], ref.Key)
	}
	require.NoError(t, os.Chtimes(filepath.Join(d.root, name), then, then))
	return ref.Key
}

// stray writes a file that the store has under no key.
func (d *disk) stray(t *testing.T, name string, then time.Time) {
	t.Helper()
	path := filepath.Join(d.root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("stray"), 0o644))
	require.NoError(t, os.Chtimes(path, then, then))
}

func (d *disk) picture(t *testing.T, id, project, key string) {
	t.Helper()
	d.exec(t, `INSERT INTO assets (id, project_id, mime_type, blob_key) VALUES ($1, $2, 'image/png', $3)`, id, project, key)
}

func (d *disk) job(t *testing.T, id, workspace, project, status, manifest string) {
	t.Helper()
	d.exec(t, `INSERT INTO translation_jobs (id, workspace_id, workspace_slug, project_id, item_name, target_locale, status, model)
		VALUES ($1, $2, '', $3, '__sync_push__', '', $4, $5)`, id, workspace, project, status, manifest)
}

func (d *disk) scan(t *testing.T, id, workspace, uploadKeys string) {
	t.Helper()
	d.exec(t, `INSERT INTO context_scan_jobs (id, workspace_id, workspace_slug, status, request)
		VALUES ($1, $2, '', 'completed', jsonb_build_object('upload_keys', $3::jsonb))`, id, workspace, uploadKeys)
}

// report counts the files. The result has one entry for each line, and the state of each
// file by its name.
func (d *disk) report(t *testing.T) (lines []string, states map[string]string, recent fileuse.Total) {
	t.Helper()
	states = map[string]string{}
	report, err := fileuse.Count(t.Context(), d.db, d.files, limit, func(f fileuse.Found) error {
		states[f.Name] = strings.TrimSpace(string(f.State) + " " + f.Kind)
		return nil
	})
	require.NoError(t, err)
	for _, l := range report.Lines {
		lines = append(lines, fmt.Sprintf("%s/%s/%s %d %d", l.State, l.Kind, l.Month, l.Files, l.Size))
	}
	return lines, states, report.Recent
}

// Every use keeps its file out of the unused ones. A use without a case here fails.
func TestEveryUseCounts(t *testing.T) {
	cases := map[string]func(t *testing.T, d *disk, key string) (kind string){
		"assets.blob_key": func(t *testing.T, d *disk, key string) string {
			d.picture(t, "a-1", "prj-1", key)
			return "picture"
		},
		"asset_variants.blob_key": func(t *testing.T, d *disk, key string) string {
			d.picture(t, "a-1", "prj-1", "another")
			d.exec(t, `INSERT INTO asset_variants (asset_id, locale, blob_key) VALUES ('a-1', 'nb', $1)`, key)
			return "picture for a language"
		},
		"context_scan_jobs.request": func(t *testing.T, d *disk, key string) string {
			d.scan(t, "scan-0", "ws-1", `"not a list"`)
			d.scan(t, "scan-1", "ws-1", `["another", "`+key+`"]`)
			return "upload for a scan"
		},
		"translation_jobs.model": func(t *testing.T, d *disk, key string) string {
			d.job(t, "push-1", "ws-1", "prj-1", "queued", key)
			return "push"
		},
		"project_deletions.file_keys": func(t *testing.T, d *disk, key string) string {
			d.exec(t, `INSERT INTO project_deletions (project_id, workspace_id, requested_at, next_attempt_at, file_keys) VALUES ('prj-9', 'ws-1', now(), now(), ARRAY['another', $1])`, key)
			return "file of a deleted project"
		},
	}
	for _, column := range fileuse.Columns() {
		t.Run(column, func(t *testing.T) {
			use, ok := cases[column]
			require.True(t, ok, "add a case for the use %s", column)
			d := newDisk(t)
			key := d.store(t, "a file", "", november)
			lines, _, _ := d.report(t)
			require.Equal(t, []string{"unused/other/2026-11 1 6"}, lines)

			kind := use(t, d, key)
			lines, _, _ = d.report(t)
			assert.Equal(t, []string{"used/" + kind + "/2026-11 1 6"}, lines)
		})
	}
}

func TestTheReportCountsByStateKindAndMonth(t *testing.T) {
	d := newDisk(t)
	d.picture(t, "a-1", "prj-1", d.store(t, "one", "", november))
	d.picture(t, "a-2", "prj-1", d.store(t, "three", "", november))
	d.picture(t, "a-3", "prj-0", d.store(t, "of a project that nobody claimed", "", december))
	d.store(t, "nobody's", "", november)
	d.store(t, "nobody's, later", "", december)
	recent := d.store(t, "new", "", limit.Add(time.Second))

	// A picture that was replaced, with its history in the feed and in the archive, and
	// one of a project that is gone.
	earlier, archived, gone := d.store(t, "before", "", november), d.store(t, "before that", "", november), d.store(t, "gone", "", november)
	d.exec(t, `INSERT INTO change_log (project_id, block_id, change_type, content_hash) VALUES ('prj-1', 'a-1', 'asset_modified', $1)`, earlier)
	d.exec(t, `INSERT INTO change_log_archive (seq, project_id, block_id, change_type, content_hash, logged_at)
		VALUES (900001, 'prj-1', 'a-1', 'variant_added', $1, now()), (900002, 'prj-9', 'a-9', 'asset_added', $2, now())`, archived, gone)

	// The first workspace has a push that runs, the second one has two that ended.
	runs := d.store(t, "a part", staging.ChunkKey("ws-1", "prj-1", digest("a part")), november)
	ended := d.store(t, "a part", staging.ChunkKey("ws-2", "prj-2", digest("a part")), november)
	d.job(t, "push-1", "ws-1", "prj-1", "processing", d.store(t, "manifest 1", "", november))
	d.job(t, "push-2", "ws-2", "prj-2", "failed", d.store(t, "manifest 2", "", november))
	d.job(t, "push-3", "ws-2", "prj-2", "completed", d.store(t, "manifest 3", "", november))

	d.stray(t, "_uploads/one/chunk-0000", november)
	d.stray(t, "ab/cd/"+digest("in another folder"), november)
	d.stray(t, digest("in no folder"), december)
	d.stray(t, "staging/"+strings.Repeat("a", 32)+"/half", november)

	lines, states, left := d.report(t)
	assert.Equal(t, []string{
		"used/part of a push/2026-11 1 6",
		"used/picture/2026-11 2 8",
		"used/picture/2026-12 1 32",
		"used/push/2026-11 1 10",
		"unused/earlier picture/2026-11 2 17",
		"unused/other/2026-11 4 32",
		"unused/other/2026-12 1 15",
		"unused/part of a push/2026-11 1 6",
		"unknown//2026-11 3 15",
		"unknown//2026-12 1 5",
	}, lines)
	assert.Equal(t, fileuse.Total{Files: 1, Size: 3}, left)
	assert.Equal(t, "used part of a push", states[runs])
	assert.Equal(t, "unused part of a push", states[ended])
	assert.NotContains(t, states, recent[:2]+"/"+recent[2:4]+"/"+recent)
}

// The parts of a push that began before its project was claimed are under the project.
func TestThePartsOfAPushThatBeganBeforeTheClaim(t *testing.T) {
	d := newDisk(t)
	before := d.store(t, "a part", staging.ChunkKey("", "prj-1", digest("a part")), november)
	d.job(t, "push-1", "", "prj-1", "queued", "")
	_, states, _ := d.report(t)
	assert.Equal(t, "used part of a push", states[before])
}

// A row of a workspace or a project that is gone is no use, as in the look before a
// deletion.
func TestARowOfAWorkspaceThatIsGoneIsNoUse(t *testing.T) {
	d := newDisk(t)
	d.exec(t, `INSERT INTO projects (id, name, workspace_id) VALUES ('prj-9', 'Gone', 'ws-9')`)
	d.picture(t, "a-9", "prj-9", d.store(t, "a picture", "", november))
	d.scan(t, "scan-9", "ws-9", `["`+d.store(t, "an upload", "", november)+`"]`)
	lines, _, _ := d.report(t)
	assert.Equal(t, []string{"unused/other/2026-11 2 18"}, lines)
}

// More files than one query looks up, with a use on each page.
func TestTheReportHasEveryPage(t *testing.T) {
	d := newDisk(t)
	for i := range 2100 {
		key := d.store(t, fmt.Sprintf("file %04d", i), "", november)
		if i%3 == 0 {
			d.picture(t, fmt.Sprintf("a-%d", i), "prj-1", key)
		}
	}
	lines, states, _ := d.report(t)
	assert.Equal(t, []string{"used/picture/2026-11 700 6300", "unused/other/2026-11 1400 12600"}, lines)
	assert.Len(t, states, 2100)
}

// A file with several uses is counted once.
func TestAFileWithSeveralUsesIsCountedOnce(t *testing.T) {
	d := newDisk(t)
	key := d.store(t, "a file", "", november)
	d.scan(t, "scan-1", "ws-1", `["`+key+`"]`)
	d.scan(t, "scan-2", "ws-2", `["`+key+`"]`)
	d.picture(t, "a-1", "prj-1", key)
	d.picture(t, "a-2", "prj-2", key)
	lines, _, _ := d.report(t)
	assert.Equal(t, []string{"used/picture/2026-11 1 6"}, lines)
}

// lister hides everything of a store except List, which is all that the report can call.
type lister struct{ blobverify.Lister }

func TestTheReportChangesNothing(t *testing.T) {
	d := newDisk(t)
	d.picture(t, "a-1", "prj-1", d.store(t, "used", "", november))
	d.store(t, "unused", "", november)
	d.stray(t, "stray", november)
	files, rows := d.onDisk(t), d.rows(t)

	statements := pgtest.Queries(t, d.db, func() {
		_, err := fileuse.Count(t.Context(), d.db, lister{d.files}, limit, func(fileuse.Found) error { return nil })
		assert.NoError(t, err)
	})
	require.NotEmpty(t, statements)
	assert.Equal(t, "begin read only", statements[0])
	for _, s := range statements[1:] {
		assert.True(t, strings.HasPrefix(s, "SELECT") || s == "rollback", s)
	}
	assert.Equal(t, files, d.onDisk(t))
	assert.Equal(t, rows, d.rows(t))
}

func (d *disk) onDisk(t *testing.T) (files []string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(d.root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Stat(path)
		files = append(files, fmt.Sprint(path, info.Size(), info.ModTime(), info.Mode()))
		return err
	}))
	return files
}

// rows is every row of the database, with the transaction that wrote it.
func (d *disk) rows(t *testing.T) (tables []string) {
	t.Helper()
	names := d.strings(t, `SELECT quote_ident(tablename) FROM pg_tables WHERE schemaname = 'public' ORDER BY 1`)
	for _, name := range names {
		tables = append(tables, name+" "+strings.Join(d.strings(t, `SELECT xmin::text || to_jsonb(r)::text FROM `+name+` r ORDER BY 1`), ","))
	}
	return tables
}

func (d *disk) strings(t *testing.T, query string) (list []string) {
	t.Helper()
	rows, err := d.db.QueryContext(t.Context(), query)
	require.NoError(t, err, query)
	defer rows.Close()
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		list = append(list, s)
	}
	require.NoError(t, rows.Err())
	return list
}

func TestTheReportStopsAtAnError(t *testing.T) {
	d := newDisk(t)
	d.store(t, "a file", "", november)
	full := errors.New("the disk is full")
	_, err := fileuse.Count(t.Context(), d.db, d.files, limit, func(fileuse.Found) error { return full })
	require.ErrorIs(t, err, full)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = fileuse.Count(ctx, d.db, d.files, limit, func(fileuse.Found) error { return nil })
	require.ErrorIs(t, err, context.Canceled)
}

// TestEveryKeyColumnIsAUse fails when a table gets a column with the key of a file that is
// not in uses.
func TestEveryKeyColumnIsAUse(t *testing.T) {
	d := newDisk(t)
	// An imported content memory is read once. Its file is not stored.
	elsewhere := []string{"tm_import_sessions.file_hash", "tm_import_sessions.file_key"}
	columns := d.strings(t, `SELECT table_name || '.' || column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND column_name ~ '(blob|file|upload|asset|media|object)_?(key|hash|digest)s?$' ORDER BY 1`)
	require.Contains(t, columns, "assets.blob_key")
	for _, column := range columns {
		if !slices.Contains(elsewhere, column) {
			assert.Contains(t, fileuse.Columns(), column, "add the column to uses in uses.go, if it has keys of the file store")
		}
	}
}
