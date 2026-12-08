package storage_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// A whole-set read joins with a hash join even when the planner's statistics
// describe both tables as empty, the state they are in right after a large
// push (#4095), and its planner settings end with the read.
func TestWholeSetReadHashJoinsOverStaleStatistics(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	for _, q := range []string{
		`CREATE TABLE ws_items (project TEXT, item TEXT, unit TEXT, PRIMARY KEY (project, item, unit))`,
		`CREATE TABLE ws_marks (project TEXT, item TEXT, unit TEXT, PRIMARY KEY (project, item, unit))`,
		`CREATE INDEX ws_items_project ON ws_items (project, item)`,
		// Statistics taken while empty, then rows the statistics do not know.
		`ANALYZE ws_items`,
		`ANALYZE ws_marks`,
		`INSERT INTO ws_items SELECT 'p', 'f' || (i / 48), 'k' || (i % 48) FROM generate_series(1, 4800) i`,
		`INSERT INTO ws_marks SELECT 'p', 'f' || (i / 48), 'k' || (i % 48) FROM generate_series(1, 4800) i`,
	} {
		_, err := db.ExecContext(ctx, q)
		require.NoError(t, err, q)
	}
	const join = `EXPLAIN SELECT m.item, COUNT(*) FROM ws_marks m
		JOIN ws_items i ON i.project = m.project AND i.item = m.item AND i.unit = m.unit
		WHERE m.project = 'p' GROUP BY m.item`

	var plan []string
	err := storage.WholeSetRead(ctx, db.DB, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, join)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return err
			}
			plan = append(plan, line)
		}
		return rows.Err()
	})
	require.NoError(t, err)
	text := strings.Join(plan, "\n")
	assert.Contains(t, text, "Hash Join", text)
	assert.NotContains(t, text, "Nested Loop", text)
	assert.NotContains(t, text, "Merge Join", text)

	var nestloop string
	require.NoError(t, db.QueryRowContext(ctx, `SHOW enable_nestloop`).Scan(&nestloop))
	assert.Equal(t, "on", nestloop, "the settings end with the read")
}
