package storage

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// MarkedRows are the rows of one table that a RowsMark covers. The table has a
// written_xid column, which a trigger sets to the transaction of each insert
// and update (stamp_written_xid), and an index that begins with the columns of
// Where and ends with written_xid.
type MarkedRows struct {
	Table string
	// Where selects the rows, over the arguments the mark is read with.
	Where string
}

// RowsMark is a state of the rows of a few tables. A reader takes it before it
// reads them, keeps it beside what it made of them, and later compares it with
// the rows (Holds). That takes a few index lookups, whatever the rows hold.
type RowsMark struct {
	// Cluster is the database cluster the transactions were counted in, empty
	// where the server's role may not read its name.
	Cluster string `json:"cluster,omitempty"`
	// Snapshot is the transactions the state holds (pg_current_snapshot).
	Snapshot string `json:"snapshot"`
	// Counts are the number of rows of each table.
	Counts []int64 `json:"counts"`
}

// MarkRows takes the mark of the rows of tables, as one statement sees them.
func MarkRows(ctx context.Context, r Runner, tables []MarkedRows, args ...any) (RowsMark, error) {
	cluster, err := ClusterName(ctx, r)
	if err != nil {
		return RowsMark{}, err
	}
	m := RowsMark{Cluster: cluster, Counts: make([]int64, len(tables))}
	columns := []string{"pg_current_snapshot()::text"}
	dest := []any{&m.Snapshot}
	for i, t := range tables {
		columns = append(columns, "(SELECT count(*) FROM "+t.Table+" WHERE "+t.Where+")")
		dest = append(dest, &m.Counts[i])
	}
	if err := r.QueryRowContext(ctx, "SELECT "+strings.Join(columns, ", "), args...).Scan(dest...); err != nil {
		return RowsMark{}, fmt.Errorf("mark the rows: %w", err)
	}
	return m, nil
}

// Holds reports whether the rows are as the mark took them: no row was written
// by a transaction the mark's snapshot does not hold, and no table has another
// number of rows. A removal lowers a count, and a row that takes the place of
// a removed one is a written one.
//
// A transaction the snapshot does not hold is at or after its oldest running
// one, which the index finds. A database restored from a dump into another
// cluster counts its transactions anew, so a mark from another cluster never
// holds, and neither does one with more transactions than the database has.
func (m RowsMark) Holds(ctx context.Context, r Runner, tables []MarkedRows, args ...any) (bool, error) {
	if m.Snapshot == "" || len(m.Counts) != len(tables) {
		return false, nil
	}
	cluster, err := ClusterName(ctx, r)
	if err != nil || cluster != m.Cluster {
		return false, err
	}
	args = append(slices.Clip(args), m.Snapshot)
	snapshot := fmt.Sprintf("$%d::pg_snapshot", len(args))
	same := []string{"pg_snapshot_xmax(pg_current_snapshot()) >= pg_snapshot_xmax(" + snapshot + ")"}
	for _, t := range tables {
		same = append(same, "NOT EXISTS (SELECT 1 FROM "+t.Table+" WHERE "+t.Where+
			" AND written_xid >= pg_snapshot_xmin("+snapshot+") AND NOT pg_visible_in_snapshot(written_xid, "+snapshot+"))")
	}
	for i, t := range tables {
		args = append(args, m.Counts[i])
		same = append(same, fmt.Sprintf("(SELECT count(*) FROM %s WHERE %s) = $%d", t.Table, t.Where, len(args)))
	}
	var holds bool
	if err := r.QueryRowContext(ctx, "SELECT "+strings.Join(same, "\n\tAND "), args...).Scan(&holds); err != nil {
		return false, fmt.Errorf("compare the rows with a mark: %w", err)
	}
	return holds, nil
}

// ClusterName returns the name of the database cluster, or "" where the
// server's role may not read it.
func ClusterName(ctx context.Context, r interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}) (string, error) {
	var may bool
	if err := r.QueryRowContext(ctx, `SELECT has_function_privilege('pg_control_system()', 'execute')`).Scan(&may); err != nil {
		return "", fmt.Errorf("name the database cluster: %w", err)
	}
	if !may {
		return "", nil
	}
	var name string
	if err := r.QueryRowContext(ctx, `SELECT system_identifier::text FROM pg_control_system()`).Scan(&name); err != nil {
		return "", fmt.Errorf("name the database cluster: %w", err)
	}
	return name, nil
}
