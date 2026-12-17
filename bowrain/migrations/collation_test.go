package migrations_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/migrations"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// Every column that holds a block id or an item name sorts as blocks.id and
// blocks.item_name do. Queries join these columns with blocks, and a
// comparison across two collations can use no index: on prod, the review
// deck's items join scanned the table once per translation, 11 seconds of a
// 12-second query. A new table with a block_id or item_name column in the
// default collation fails here.
func TestBlockKeyColumnsShareTheBlocksCollation(t *testing.T) {
	db := pgtest.NewTestDB(t)
	require.NoError(t, migrations.Apply(db, nil))

	var want string
	require.NoError(t, db.QueryRowContext(t.Context(), `
		SELECT co.collname FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid
		JOIN pg_collation co ON co.oid = a.attcollation
		WHERE c.relname = 'blocks' AND c.relnamespace = current_schema()::regnamespace
		  AND a.attname = 'id'`).Scan(&want))
	require.Equal(t, "C", want)

	rows, err := db.QueryContext(t.Context(), `
		SELECT c.relname || '.' || a.attname, co.collname
		FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid
		JOIN pg_collation co ON co.oid = a.attcollation
		WHERE c.relnamespace = current_schema()::regnamespace
		  AND c.relkind IN ('r', 'p') AND NOT c.relispartition
		  AND a.attnum > 0 AND NOT a.attisdropped
		  AND (a.attname IN ('block_id', 'item_name')
		       OR (c.relname = 'blocks' AND a.attname = 'id')
		       OR (c.relname = 'items' AND a.attname = 'name'))
		ORDER BY 1`)
	require.NoError(t, err)
	defer rows.Close()
	var checked int
	for rows.Next() {
		var column, collation string
		require.NoError(t, rows.Scan(&column, &collation))
		assert.Equal(t, want, collation, "%s: compare it with blocks in the same collation", column)
		checked++
	}
	require.NoError(t, rows.Err())
	assert.Greater(t, checked, 20, "the query found the block key columns")
}
