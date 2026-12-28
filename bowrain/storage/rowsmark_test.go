package storage_test

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// markedTable makes a table of notes in two boxes with the written_xid column
// and returns the rows of a box.
func markedTable(t *testing.T, db *storage.PgDB) []storage.MarkedRows {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `
		CREATE FUNCTION stamp_written_xid() RETURNS trigger LANGUAGE plpgsql AS $fn$
			BEGIN NEW.written_xid := pg_current_xact_id(); RETURN NEW; END $fn$;
		CREATE TABLE notes (box TEXT, id INT, note TEXT, written_xid xid8 NOT NULL DEFAULT '0');
		CREATE TRIGGER notes_written_xid BEFORE INSERT OR UPDATE ON notes FOR EACH ROW EXECUTE FUNCTION stamp_written_xid();
		INSERT INTO notes SELECT box, id, 'a note' FROM unnest(ARRAY['a', 'b']) box, generate_series(1, 5) id`)
	require.NoError(t, err)
	return []storage.MarkedRows{{Table: "notes", Where: "box = $1"}}
}

func TestRowsMark_HoldsUntilARowChanges(t *testing.T) {
	for name, tc := range map[string]struct {
		statement string
		holds     bool
	}{
		"nothing":                        {`SELECT 1`, true},
		"a row of the other box":         {`UPDATE notes SET note = 'new' WHERE box = 'b'`, true},
		"a new row":                      {`INSERT INTO notes VALUES ('a', 6, 'a note')`, false},
		"a changed row":                  {`UPDATE notes SET note = 'new' WHERE box = 'a' AND id = 1`, false},
		"a row written as it was":        {`UPDATE notes SET note = note WHERE box = 'a' AND id = 1`, false},
		"a removed row":                  {`DELETE FROM notes WHERE box = 'a' AND id = 1`, false},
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
			mark, err := storage.MarkRows(t.Context(), db, rows, "a")
			require.NoError(t, err)
			assert.Equal(t, []int64{5}, mark.Counts)
			_, err = db.ExecContext(t.Context(), tc.statement)
			require.NoError(t, err)
			holds, err := mark.Holds(t.Context(), db, rows, "a")
			require.NoError(t, err)
			assert.Equal(t, tc.holds, holds)
		})
	}
}

// A transaction that was open when the mark was taken is not a part of it,
// though it began before the mark and wrote before it. The mark holds until
// the transaction commits.
func TestRowsMark_DoesNotHoldWhatWasOpenWhenItWasTaken(t *testing.T) {
	db := pgtest.NewTestDB(t)
	rows := markedTable(t, db)
	ctx := t.Context()
	open, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = open.Rollback() })
	_, err = open.ExecContext(ctx, `UPDATE notes SET note = 'new' WHERE box = 'a' AND id = 1`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE notes SET note = 'newer' WHERE box = 'a' AND id = 2`)
	require.NoError(t, err)

	mark, err := storage.MarkRows(ctx, db, rows, "a")
	require.NoError(t, err)
	holds, err := mark.Holds(ctx, db, rows, "a")
	require.NoError(t, err)
	assert.True(t, holds, "nothing is committed since")

	require.NoError(t, open.Commit())
	holds, err = mark.Holds(ctx, db, rows, "a")
	require.NoError(t, err)
	assert.False(t, holds, "the change arrived after the mark")
}

// Transactions are counted for one database cluster. A mark from another one,
// or from this one with more transactions than it has now, does not hold.
func TestRowsMark_OfAnotherClusterDoesNotHold(t *testing.T) {
	db := pgtest.NewTestDB(t)
	rows := markedTable(t, db)
	mark, err := storage.MarkRows(t.Context(), db, rows, "a")
	require.NoError(t, err)
	require.NotEmpty(t, mark.Cluster)
	var now int64
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT pg_current_xact_id()::text::bigint`).Scan(&now))
	ahead := strconv.FormatInt(now+1_000_000, 10)

	for name, change := range map[string]func(m *storage.RowsMark){
		"another cluster":      func(m *storage.RowsMark) { m.Cluster = "7" },
		"a later state":        func(m *storage.RowsMark) { m.Snapshot = ahead + ":" + ahead + ":" },
		"a mark of no tables":  func(m *storage.RowsMark) { m.Counts = nil },
		"a mark with no state": func(m *storage.RowsMark) { m.Snapshot = "" },
	} {
		t.Run(name, func(t *testing.T) {
			other := mark
			change(&other)
			holds, err := other.Holds(t.Context(), db, rows, "a")
			require.NoError(t, err)
			assert.False(t, holds)
		})
	}
}
