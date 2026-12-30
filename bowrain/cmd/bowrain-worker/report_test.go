package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/migrations"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/fileuse"
	"github.com/neokapi/neokapi/bowrain/storage/localblob"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// reportEnv sets a new database and a new folder for files, both empty.
func reportEnv(t *testing.T) (db *storage.PgDB, dir string) {
	t.Helper()
	dbURL := pgtest.NewEmptyDatabase(t)
	db, err := storage.OpenPostgres(dbURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, migrations.Apply(db, nil))
	dir = t.TempDir()
	t.Setenv("BOWRAIN_DATABASE_URL", dbURL)
	t.Setenv("BLOB_STORAGE_LOCAL_DIR", dir)
	t.Setenv("BLOB_STORAGE_BACKEND", "")
	t.Setenv("S3_BLOB_BUCKET", "")
	return db, dir
}

func TestReportUnusedFiles(t *testing.T) {
	db, dir := reportEnv(t)
	files, err := localblob.New(dir)
	require.NoError(t, err)
	store := func(content string, age time.Duration) string {
		ref, err := files.Upload(t.Context(), []byte(content), corestorage.UploadOptions{})
		require.NoError(t, err)
		name := filepath.Join(ref.Key[:2], ref.Key[2:4], ref.Key)
		then := time.Now().Add(-age)
		require.NoError(t, os.Chtimes(filepath.Join(dir, name), then, then))
		return ref.Key
	}
	const day = 24 * time.Hour
	used, unused, recent := store("used", 8*day), store("unused", 8*day), store("recent", 6*day)
	_, err = db.ExecContext(t.Context(), `INSERT INTO projects (id, name, workspace_id) VALUES ('prj-1', 'Docs', '')`)
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), `INSERT INTO assets (id, project_id, mime_type, blob_key) VALUES ('a-1', 'prj-1', 'image/png', $1)`, used)
	require.NoError(t, err)

	var out bytes.Buffer
	require.NoError(t, reportUnusedFiles(nil, &out))
	lines := strings.Split(out.String(), "\n")
	assert.Equal(t, []string{"STATE", "KIND", "MONTH", "FILES", "SIZE"}, strings.Fields(lines[0]))
	month := time.Now().Add(-8 * day).UTC().Format("2006-01")
	assert.Equal(t, []string{"used", "picture", month, "1", "0.0", "MB"}, strings.Fields(lines[1]))
	assert.Equal(t, []string{"unused", "other", month, "1", "0.0", "MB"}, strings.Fields(lines[2]))
	assert.Contains(t, out.String(), "last 7 days")
	assert.NotContains(t, out.String(), unused, "the names go to a file, and only with --keys")

	names := filepath.Join(t.TempDir(), "names.tsv")
	require.NoError(t, reportUnusedFiles([]string{"--keys", names}, &out))
	raw, err := os.ReadFile(names)
	require.NoError(t, err)
	fields := strings.Split(strings.TrimSpace(string(raw)), "\t")
	require.Len(t, fields, 5)
	assert.Equal(t, []string{"unused", "other"}, fields[:2])
	assert.Equal(t, []string{"6", unused[:2] + "/" + unused[2:4] + "/" + unused}, fields[3:])
	assert.NotContains(t, string(raw), recent)

	require.ErrorIs(t, reportUnusedFiles([]string{"--keys", names}, &out), os.ErrExist, "an existing file is not replaced")
	again, err := os.ReadFile(names)
	require.NoError(t, err)
	assert.Equal(t, raw, again)
}

func TestReportUnusedFilesStopsWithoutItsStores(t *testing.T) {
	t.Run("no folder", func(t *testing.T) {
		_, dir := reportEnv(t)
		missing := filepath.Join(dir, "missing")
		t.Setenv("BLOB_STORAGE_LOCAL_DIR", missing)
		require.ErrorIs(t, reportUnusedFiles(nil, &bytes.Buffer{}), os.ErrNotExist)
		assert.NoDirExists(t, missing)
	})
	t.Run("no bucket", func(t *testing.T) {
		reportEnv(t)
		t.Setenv("BLOB_STORAGE_BACKEND", "s3")
		require.ErrorContains(t, reportUnusedFiles(nil, &bytes.Buffer{}), "S3_BLOB_BUCKET is required")
	})
	t.Run("no database", func(t *testing.T) {
		reportEnv(t)
		t.Setenv("BOWRAIN_DATABASE_URL", "")
		require.ErrorContains(t, reportUnusedFiles(nil, &bytes.Buffer{}), "BOWRAIN_DATABASE_URL is required")
	})
	t.Run("an argument it does not have", func(t *testing.T) {
		require.ErrorContains(t, reportUnusedFiles([]string{"delete"}, &bytes.Buffer{}), `unknown argument "delete"`)
	})
}

// A command with a mistake in its name must not start a worker.
func TestAnUnknownCommandStartsNoWorker(t *testing.T) {
	args := os.Args
	t.Cleanup(func() { os.Args = args })
	t.Setenv("BOWRAIN_DATABASE_URL", "")
	os.Args = []string{"bowrain-worker", "report-unused-file"}
	require.ErrorContains(t, run(), `unknown command "report-unused-file"`)
}

func TestTheReportHasTheTotals(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, printReport(&out, &fileuse.Report{
		Lines: []fileuse.Line{
			{State: fileuse.Unused, Kind: "other", Month: "2026-10", Files: 2, Size: 1_500_000},
			{State: fileuse.Unused, Kind: "other", Month: "2026-11", Files: 3, Size: 2_000_000},
		},
		Recent: fileuse.Total{Files: 4, Size: 100_000},
	}))
	assert.Equal(t, `STATE     KIND   MONTH        FILES  SIZE
unused    other  2026-10      2      1.5 MB
unused    other  2026-11      3      2.0 MB
used             all          0      0.0 MB
unused           all          5      3.5 MB
unknown          all          0      0.0 MB
left out         last 7 days  4      0.1 MB
`, out.String())
}
