package store

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A write of a large file looks up the translations owed a draft before the
// planner has statistics about the file. The rows it reads grow with the file,
// and not with its blocks times its decisions.
func TestOwedRevisions_ReadsALargeFileOnce(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	proj := createTestProject(t, s).ID
	tx, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	const blocks = 1500
	for _, q := range []string{
		`INSERT INTO blocks (project_id, id, item_name, item_id, source_id, source_revision)
		 SELECT $1, 'b' || i, 'f', 'f', 'k' || i, 'now' FROM generate_series(1, $2::int) i`,
		`INSERT INTO translations (project_id, block_id, locale, text, target_json)
		 SELECT $1, 'b' || i, 'fr', 'Bonjour', '{"runs":[{"text":"Bonjour"}]}' FROM generate_series(1, $2::int) i`,
		`INSERT INTO unit_decisions (project_id, item_name, item_id, unit, variant, basis)
		 SELECT $1, 'f', 'f', 'k' || i, 'fr', 'then' FROM generate_series(1, $2::int) i`,
	} {
		_, err := tx.ExecContext(ctx, q, proj, blocks)
		require.NoError(t, err)
	}
	ids := make([]string, blocks)
	for i := range ids {
		ids[i] = fmt.Sprintf("b%d", i+1)
	}
	read := func() (n int) {
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT COALESCE(sum(COALESCE(idx_tup_fetch, 0) + seq_tup_read), 0)
			FROM pg_stat_xact_user_tables WHERE relname LIKE 'translations%' OR relname IN ('blocks', 'unit_decisions')`).Scan(&n))
		return n
	}
	before := read()
	owed, err := owedRevisions(ctx, tx, proj, "main", ids)
	require.NoError(t, err)
	assert.Len(t, owed, blocks)
	assert.LessOrEqual(t, read()-before, 5*blocks, "rows read")
}
