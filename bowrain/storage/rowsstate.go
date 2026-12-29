package storage

import (
	"context"
	"fmt"
	"strings"
)

// RowsState names the state of the rows of a few tables. Two equal names, taken
// at any two times, are names of the same rows, so a reader that keeps a name
// beside what it read finds out whether to read again. The reads and the name
// belong to one transaction that sees one state (REPEATABLE READ). A name takes
// a scan of the index over written_xid and reads no text.
//
// The name has, of each table, a digest of how many of its rows each transaction
// wrote last (written_xid). A write moves a row to another transaction, and a
// removal lowers the number of one. No later write adds to the rows of a
// transaction that has ended, so equal numbers are numbers of the same rows.
// Writes to other rows, and transactions that are still open, change no name.
//
// A database restored to an earlier time counts its transactions from there, so
// the name has the start of the database too, and is another one after each
// start.
func RowsState(ctx context.Context, r Runner, tables []MarkedRows, args ...any) (string, error) {
	state := make([]string, 1+len(tables))
	columns := []string{"extract(epoch FROM pg_postmaster_start_time())::text"}
	dest := []any{&state[0]}
	for i, t := range tables {
		columns = append(columns, `(SELECT encode(sha256(convert_to(COALESCE(string_agg(w.written_xid::text || ':' || w.n::text, ' ' ORDER BY w.written_xid), ''), 'UTF8')), 'hex')
			FROM (SELECT written_xid, count(*) AS n FROM `+t.Table+" WHERE "+t.Where+" GROUP BY written_xid) w)")
		dest = append(dest, &state[i+1])
	}
	if err := r.QueryRowContext(ctx, "SELECT "+strings.Join(columns, ",\n\t"), args...).Scan(dest...); err != nil {
		return "", fmt.Errorf("name the state of the rows: %w", err)
	}
	for i, t := range tables {
		state[i+1] = t.Table + " " + state[i+1]
	}
	return strings.Join(state, " "), nil
}
