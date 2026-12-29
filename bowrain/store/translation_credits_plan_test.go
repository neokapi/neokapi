package store

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// The first push of a large project looks up what it left before the planner
// has statistics about it. The rows it reads grow with the push, and not with
// the push times the translations of a language.
func TestCreditMovedWriters_ReadsALargePushOnce(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	proj := createTestProject(t, s).ID
	tx, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	const blocks = 1500
	for _, q := range []string{
		`INSERT INTO blocks (project_id, id, item_name, source_id)
		 SELECT $1, 'b' || i, 'f' || (i / 100), 'k' || i FROM generate_series(1, $2::int) i`,
		`INSERT INTO translations (project_id, block_id, locale, text, target_json)
		 SELECT $1, 'b' || i, l, 'Bonjour', '{"runs":[{"text":"Bonjour"}]}' FROM generate_series(1, $2::int) i, unnest(ARRAY['fr','nb']) l`,
	} {
		_, err := tx.ExecContext(ctx, q, proj, blocks)
		require.NoError(t, err)
	}
	var touched []platstore.TranslationRef
	for i := 1; i <= blocks; i++ {
		for _, l := range []string{"fr", "nb"} {
			touched = append(touched, platstore.TranslationRef{ItemName: fmt.Sprintf("f%d", i/100), Unit: fmt.Sprintf("k%d", i), Variant: l})
		}
	}
	read := func() (n int) {
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT COALESCE(sum(COALESCE(idx_tup_fetch, 0) + seq_tup_read), 0)
			FROM pg_stat_xact_user_tables WHERE relname LIKE 'translations%'`).Scan(&n))
		return n
	}
	before := read()
	require.NoError(t, creditMovedWriters(ctx, tx, proj, "main", "member-a", touched, nil))
	assert.LessOrEqual(t, read()-before, 2*len(touched), "translations read")

	var nestloop string
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT current_setting('enable_nestloop')`).Scan(&nestloop))
	assert.Equal(t, "on", nestloop, "the statements after it are planned as before")
}
