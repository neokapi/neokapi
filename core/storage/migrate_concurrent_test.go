package storage_test

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A migration whose own statements violate a UNIQUE constraint is a real fault,
// not a lost race with a concurrent applier. It must surface immediately with
// the failing migration named — not be retried for the bounded lost-race window
// and then reported as a timeout.
func TestMigrate_UniqueViolationInMigrationSQLFailsFast(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	defer db.Close()

	migrations := []storage.Migration{
		{
			Version:     1,
			Description: "create table",
			SQL:         `CREATE TABLE widget (id INTEGER PRIMARY KEY, sku TEXT NOT NULL UNIQUE)`,
		},
		{
			Version:     2,
			Description: "backfill colliding rows",
			SQL: `INSERT INTO widget (sku) VALUES ('a');
			      INSERT INTO widget (sku) VALUES ('a');`,
		},
	}

	start := time.Now()
	err = storage.Migrate(db, "testns", migrations)
	elapsed := time.Since(start)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "apply migration 2")
	assert.Contains(t, err.Error(), "UNIQUE constraint failed")
	// The lost-race retry window is 15s; a genuine violation must not wait it out.
	assert.Less(t, elapsed, 5*time.Second, "migration failure was retried instead of surfacing")
}

// Concurrent openers of the same fresh database (converge workers all opening
// the project content memory) must each get a migrated DB, with every migration applied
// exactly once.
func TestMigrate_ConcurrentOpenersOfSameDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	migrations := []storage.Migration{
		{Version: 1, Description: "create", SQL: `CREATE TABLE widget (id INTEGER PRIMARY KEY)`},
		{Version: 2, Description: "extend", SQL: `ALTER TABLE widget ADD COLUMN sku TEXT`},
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for i := range workers {
		wg.Go(func() {
			db, err := storage.Open(path)
			if err != nil {
				errs[i] = err
				return
			}
			defer db.Close()
			errs[i] = storage.Migrate(db, "testns", migrations)
		})
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "worker %d", i)
	}

	db, err := storage.Open(path)
	require.NoError(t, err)
	defer db.Close()

	var applied int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM testns`).Scan(&applied))
	assert.Equal(t, len(migrations), applied, "each migration recorded exactly once")
}

// Open serializes per database file, not process-wide: an opener parked on one
// busy database must not block opens of an unrelated one.
func TestOpen_LocksArePerPath(t *testing.T) {
	dir := t.TempDir()
	a, err := storage.Open(filepath.Join(dir, "a.db"))
	require.NoError(t, err)
	defer a.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 20 {
			db, err := storage.Open(filepath.Join(dir, "b.db"))
			if err != nil {
				return
			}
			db.Close()
		}
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("opens of an unrelated database did not make progress")
	}
}

// The migrations a database lacks are applied together. One that fails leaves
// the version and the tables of before, and a corrected one then applies.
func TestMigrate_AFailedMigrationLeavesTheVersionOfBefore(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "failed.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	version := func() (v int) {
		require.NoError(t, db.QueryRow("SELECT COALESCE(MAX(version), 0) FROM schema_together").Scan(&v))
		return v
	}
	migrations := []storage.Migration{{Version: 1, Description: "first", SQL: "CREATE TABLE a (x TEXT)"}}
	require.NoError(t, storage.Migrate(db, "schema_together", migrations))

	second := storage.Migration{Version: 2, Description: "second", SQL: "CREATE TABLE b (x TEXT)"}
	broken := storage.Migration{Version: 3, Description: "third", SQL: "INSERT INTO missing VALUES (1)"}
	err = storage.Migrate(db, "schema_together", append(migrations, second, broken))
	require.ErrorContains(t, err, "apply migration 3 (third)")
	assert.Equal(t, 1, version())
	_, err = db.Exec("SELECT x FROM b")
	require.Error(t, err, "the second migration is not there without the third")

	broken.SQL = "CREATE TABLE c (x TEXT)"
	require.NoError(t, storage.Migrate(db, "schema_together", append(migrations, second, broken)))
	assert.Equal(t, 3, version())
	_, err = db.Exec("INSERT INTO b VALUES ('x'); INSERT INTO c VALUES ('x')")
	require.NoError(t, err)
}
