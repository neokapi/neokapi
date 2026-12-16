package storage_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

var lockTimeoutMigrations = []storage.Migration{
	{Version: 1, Description: "a table", SQL: `CREATE TABLE IF NOT EXISTS lock_timeout_t (name TEXT PRIMARY KEY)`},
	{Version: 2, Description: "its key sorts in C", SQL: `
		SET LOCAL lock_timeout = '200ms';
		ALTER TABLE IF EXISTS lock_timeout_t ALTER COLUMN name TYPE TEXT COLLATE "C";`},
}

// A migration that gives up on a table lock leaves the database as it found
// it: its change is rolled back, its version is not recorded, and the next
// pass applies it. That is what lets a migration carry a short lock_timeout
// rather than queue every query behind its lock while a long one runs.
func TestMigrationThatTimesOutOnATableLockRecordsNothing(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	const ledger = "lock_timeout_schema_migrations"
	require.NoError(t, storage.MigratePostgresNS(db, ledger, lockTimeoutMigrations[:1]))

	collation := func() string {
		var c string
		require.NoError(t, db.QueryRowContext(ctx, `
			SELECT COALESCE(co.collname, 'default') FROM pg_attribute a
			LEFT JOIN pg_collation co ON co.oid = a.attcollation AND a.attcollation <> 100
			WHERE a.attrelid = 'lock_timeout_t'::regclass AND a.attname = 'name'`).Scan(&c))
		return c
	}
	version := func() int {
		var v int
		require.NoError(t, db.QueryRowContext(ctx, "SELECT MAX(version) FROM "+ledger).Scan(&v))
		return v
	}

	// A reader holds the table, as a long query would.
	reader, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = reader.ExecContext(ctx, `LOCK TABLE lock_timeout_t IN ACCESS SHARE MODE`)
	require.NoError(t, err)

	err = storage.MigratePostgresNS(db, ledger, lockTimeoutMigrations)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "lock timeout")
	assert.Equal(t, 1, version(), "the timed-out migration is not recorded")
	assert.Equal(t, "default", collation(), "the timed-out migration changed nothing")

	require.NoError(t, reader.Rollback())
	require.NoError(t, storage.MigratePostgresNS(db, ledger, lockTimeoutMigrations))
	assert.Equal(t, 2, version())
	assert.Equal(t, "C", collation())
}
