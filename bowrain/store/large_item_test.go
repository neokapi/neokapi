package store

import (
	"strconv"
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A push asks about every text of its files at once and removes every text a file
// lost at once. PostgreSQL takes 65,535 parameters in one statement, so an item
// with more texts is read and pruned by arrays.
func TestAnItemOfAnySize(t *testing.T) {
	const texts = 70_000
	db := pgtest.NewTestDB(t)
	s, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "large.csv", Format: "csv", ItemType: "file"}))
	_, err = db.ExecContext(ctx, `INSERT INTO blocks (project_id, stream, item_name, id, source_id)
		SELECT $1, 'main', 'large.csv', 'b' || n, 'b' || n FROM generate_series(1, $2::int) n`, p.ID, texts)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, author, directed)
		VALUES ($1, 'main', 'b70000', 'fr', 'target_added', 'Bonjour', 'u-ada', true)`, p.ID)
	require.NoError(t, err)
	require.NoError(t, s.RecordSelfReview(ctx, p.ID, "main", "b70000", "fr", "u-ada", "Bonjour"))

	ids := make([]string, texts)
	for i := range ids {
		ids[i] = "b" + strconv.Itoa(i+1)
	}
	last := platstore.TargetRef{BlockID: "b70000", Locale: "fr"}
	authors, err := s.LastTargetAuthors(ctx, p.ID, "main", ids, []string{"fr", "de"})
	require.NoError(t, err)
	assert.Equal(t, map[platstore.TargetRef]string{last: "u-ada"}, authors)
	directed, err := s.DirectedTargets(ctx, p.ID, "main", ids, []string{"fr", "de"})
	require.NoError(t, err)
	assert.Equal(t, map[platstore.TargetRef]bool{last: true}, directed)
	reviews, err := s.SelfReviews(ctx, p.ID, "main", ids, []string{"fr", "de"})
	require.NoError(t, err)
	assert.Equal(t, "u-ada", reviews[last].By)

	n, err := s.PruneItemBlocks(ctx, p.ID, "main", "large.csv", []string{"b7"})
	require.NoError(t, err)
	assert.Equal(t, texts-1, n)
	left, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main"})
	require.NoError(t, err)
	require.Len(t, left, 1)
	assert.Equal(t, "b7", left[0].Block.ID)
}
