package pgtest

import (
	"context"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/bowrain/storage"
)

// GenericPlan returns the plan PostgreSQL chooses for query as a generic
// prepared statement, the plan a cached statement switches to after a few
// executions. In a generic plan a parameter has no known value, so a partial
// index is usable only when the query itself implies the index's predicate:
// a condition `source_id = $4` alone does not show that the unit is not
// empty, which the index on a block's unit requires.
//
// Sequential scans are disabled for the explain, so an empty test table still
// shows which index the planner would take. The statement runs in a
// transaction that is rolled back. The arguments are text values.
func GenericPlan(t testing.TB, db *storage.PgDB, query string, args ...string) string {
	t.Helper()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	// A prepared statement belongs to the session, not the transaction, so it
	// is released before the connection goes back to the pool.
	defer tx.Rollback()                                                         //nolint:errcheck // the explain writes nothing
	defer tx.ExecContext(context.Background(), "DEALLOCATE generic_plan_probe") //nolint:errcheck // released with the session otherwise
	for _, set := range []string{
		"SET LOCAL plan_cache_mode = force_generic_plan",
		"SET LOCAL enable_seqscan = off",
		"PREPARE generic_plan_probe AS " + query,
	} {
		if _, err := tx.ExecContext(ctx, set); err != nil {
			t.Fatalf("%s: %v", strings.SplitN(set, " AS ", 2)[0], err)
		}
	}
	// EXECUTE takes its arguments as SQL text, not as bound parameters.
	values := make([]string, len(args))
	for i, a := range args {
		values[i] = "'" + strings.ReplaceAll(a, "'", "''") + "'"
	}
	rows, err := tx.QueryContext(ctx, "EXPLAIN EXECUTE generic_plan_probe("+strings.Join(values, ", ")+")")
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("read the plan: %v", err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the plan: %v", err)
	}
	return plan.String()
}
