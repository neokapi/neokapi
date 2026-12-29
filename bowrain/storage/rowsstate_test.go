package storage_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

func stateOf(t *testing.T, r storage.Runner, rows []storage.MarkedRows, box string) string {
	t.Helper()
	state, err := storage.RowsState(t.Context(), r, rows, box)
	require.NoError(t, err)
	return state
}

func TestRowsState_ChangesWithTheRows(t *testing.T) {
	for name, tc := range map[string]struct {
		statement string
		same      bool
	}{
		"nothing":                        {`SELECT 1`, true},
		"a row of the other box":         {`UPDATE notes SET note = 'new' WHERE box = 'b'`, true},
		"a new row":                      {`INSERT INTO notes VALUES ('a', 6, 'a note')`, false},
		"a changed row":                  {`UPDATE notes SET note = 'new' WHERE box = 'a' AND id = 1`, false},
		"every row changed":              {`UPDATE notes SET note = 'new' WHERE box = 'a'`, false},
		"a removed row":                  {`DELETE FROM notes WHERE box = 'a' AND id = 1`, false},
		"the row written last removed":   {`DELETE FROM notes WHERE box = 'a' AND id = 5`, false},
		"a row in place of another":      {`DELETE FROM notes WHERE box = 'a' AND id = 1; INSERT INTO notes VALUES ('a', 1, 'new')`, false},
		"a row that moves to the box":    {`UPDATE notes SET box = 'a' WHERE box = 'b' AND id = 1`, false},
		"a row that leaves the box":      {`UPDATE notes SET box = 'b' WHERE box = 'a' AND id = 1`, false},
		"a change that is rolled back":   {`BEGIN; UPDATE notes SET note = 'new' WHERE box = 'a'; ROLLBACK`, true},
		"a change inside a savepoint":    {`BEGIN; SAVEPOINT s; UPDATE notes SET note = 'new' WHERE box = 'a' AND id = 1; RELEASE s; COMMIT`, false},
		"other transactions in between":  {`CREATE TABLE other (id INT)`, true},
		"no row left in either box":      {`DELETE FROM notes`, false},
		"a row of the other box is gone": {`DELETE FROM notes WHERE box = 'b' AND id = 1`, true},
	} {
		t.Run(name, func(t *testing.T) {
			db := pgtest.NewTestDB(t)
			rows := markedTable(t, db)
			before := stateOf(t, db, rows, "a")
			_, err := db.ExecContext(t.Context(), tc.statement)
			require.NoError(t, err)
			assert.Equal(t, tc.same, before == stateOf(t, db, rows, "a"))
		})
	}
}

// A transaction that writes before the state is named and commits after it
// changes the state when it commits, though a later transaction had already
// written. An open transaction changes no state.
func TestRowsState_ChangesWhenATransactionCommits(t *testing.T) {
	db := pgtest.NewTestDB(t)
	rows := markedTable(t, db)
	ctx := t.Context()
	quiet := stateOf(t, db, rows, "a")
	open, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = open.Rollback() })
	_, err = open.ExecContext(ctx, `UPDATE notes SET note = 'new' WHERE box = 'a' AND id = 1`)
	require.NoError(t, err)
	assert.Equal(t, quiet, stateOf(t, db, rows, "a"))
	_, err = db.ExecContext(ctx, `UPDATE notes SET note = 'newer' WHERE box = 'a' AND id = 2`)
	require.NoError(t, err)

	before := stateOf(t, db, rows, "a")
	assert.NotEqual(t, quiet, before)
	assert.Equal(t, before, stateOf(t, db, rows, "a"), "nothing is committed since")
	require.NoError(t, open.Commit())
	assert.NotEqual(t, before, stateOf(t, db, rows, "a"))
}

// The rows of a restored copy can have transactions this database has not
// reached. A write by a transaction with a lower id changes the state all the
// same, and so does one by a transaction that already wrote other rows.
func TestRowsState_ChangesWithAnyTransaction(t *testing.T) {
	db := pgtest.NewTestDB(t)
	rows := markedTable(t, db)
	ctx := t.Context()
	_, err := db.ExecContext(ctx, `DROP TRIGGER notes_written_xid ON notes; UPDATE notes SET written_xid = '900000000000' WHERE box = 'a'`)
	require.NoError(t, err)
	seen := map[string]string{stateOf(t, db, rows, "a"): "the copy"}
	for _, statement := range []string{
		`UPDATE notes SET written_xid = '9' WHERE box = 'a' AND id = 1`,
		`UPDATE notes SET written_xid = '10' WHERE box = 'a' AND id = 2`,
		`UPDATE notes SET written_xid = '10' WHERE box = 'a' AND id = 1`,
		`UPDATE notes SET written_xid = '18446744073709551615' WHERE box = 'a' AND id = 3`,
		`DELETE FROM notes WHERE box = 'a' AND id = 3`,
		`DELETE FROM notes WHERE box = 'a' AND id = 2`,
	} {
		_, err := db.ExecContext(ctx, statement)
		require.NoError(t, err)
		state := stateOf(t, db, rows, "a")
		assert.Empty(t, seen[state], "the state after %s", statement)
		seen[state] = statement
	}
}

// The reads of a transaction that sees one state, and the state named in it,
// belong together: a row written after the transaction began and removed before
// the next name is in neither.
func TestRowsState_IsOfTheTransactionsReads(t *testing.T) {
	db := pgtest.NewTestDB(t)
	rows := markedTable(t, db)
	ctx := t.Context()
	before := stateOf(t, db, rows, "a")
	reader, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	require.NoError(t, err)
	t.Cleanup(func() { _ = reader.Rollback() })
	require.Equal(t, before, stateOf(t, reader, rows, "a"))

	_, err = db.ExecContext(ctx, `INSERT INTO notes VALUES ('a', 6, 'a note')`)
	require.NoError(t, err)
	var seen int
	require.NoError(t, reader.QueryRowContext(ctx, `SELECT count(*) FROM notes WHERE box = 'a'`).Scan(&seen))
	assert.Equal(t, 5, seen)
	assert.Equal(t, before, stateOf(t, reader, rows, "a"))
	assert.NotEqual(t, before, stateOf(t, db, rows, "a"))

	_, err = db.ExecContext(ctx, `DELETE FROM notes WHERE box = 'a' AND id = 6`)
	require.NoError(t, err)
	assert.Equal(t, before, stateOf(t, db, rows, "a"), "the box has the rows it had")
}

// A database that is restored counts its transactions from an earlier one, and
// starts to serve it. So a name is of one start of the database.
func TestRowsState_HasTheStartOfTheDatabase(t *testing.T) {
	db := pgtest.NewTestDB(t)
	rows := markedTable(t, db)
	var started string
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT extract(epoch FROM pg_postmaster_start_time())::text`).Scan(&started))
	require.NotEmpty(t, started)
	assert.Equal(t, started, strings.Fields(stateOf(t, db, rows, "a"))[0])
}

func TestRowsState_CannotBeRead(t *testing.T) {
	db := pgtest.NewTestDB(t)
	rows := markedTable(t, db)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	state, err := storage.RowsState(ctx, db, rows, "a")
	require.Error(t, err)
	assert.Empty(t, state)
}
