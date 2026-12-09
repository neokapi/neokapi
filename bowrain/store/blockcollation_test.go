package store_test

import (
	"fmt"
	"slices"
	"testing"
	"unicode"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Block ids are mixed-case, and every database orders them byte by byte, as
// the SQLite store does. Under an en_US.UTF-8 collation (glibc, macOS) the
// database would put "a1" before "B2"; the CI image compares bytes either way,
// so the order alone cannot fail there. The collation of the columns can.
func TestBlockIDsAndItemNamesCompareByteByByte(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()

	for _, col := range []string{"id", "item_name"} {
		var collation string
		require.NoError(t, db.QueryRowContext(ctx, `
			SELECT COALESCE(c.collname, '')
			  FROM pg_attribute a
			  LEFT JOIN pg_collation c ON c.oid = a.attcollation
			 WHERE a.attrelid = 'blocks'::regclass AND a.attname = $1`, col).Scan(&collation))
		assert.Equal(t, "C", collation, "blocks.%s compares byte by byte", col)
	}

	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p1", Name: "Collation", DefaultSourceLanguage: model.LocaleID("en"),
	}))
	put := func(item string, n int) {
		blocks := make([]*model.Block, 0, n)
		for i := range n {
			b := &model.Block{ID: fmt.Sprintf("%s-%d", item, i), Translatable: true}
			b.SetSourceText(fmt.Sprintf("Text %s %d", item, i))
			blocks = append(blocks, b)
		}
		require.NoError(t, cs.StoreBlocksForItem(ctx, "p1", "main", item, blocks))
	}
	put("guide.md", 30)
	put("Header.tsx", 30)

	byID, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p1", Stream: "main"})
	require.NoError(t, err)
	ids := make([]string, 0, len(byID))
	for _, sb := range byID {
		ids = append(ids, sb.Block.ID)
	}
	require.True(t, mixedCase(ids), "the store's ids mix upper and lower case: %v", ids)
	assert.True(t, slices.IsSorted(ids), "ids come back in byte order: %v", ids)

	mid := ids[len(ids)/2]
	after, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p1", Stream: "main", AfterID: mid})
	require.NoError(t, err)
	var rest []string
	for _, sb := range after {
		rest = append(rest, sb.Block.ID)
	}
	assert.Equal(t, ids[len(ids)/2+1:], rest, "the cursor compares as the order sorts")

	var items []string
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT item_name FROM blocks WHERE project_id = 'p1' ORDER BY item_name`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		items = append(items, name)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"Header.tsx", "guide.md"}, items, "item names sort the same way")
}

// mixedCase reports whether the ids start with both upper- and lower-case
// letters, so an order that folds case would differ from byte order.
func mixedCase(ids []string) bool {
	var upper, lower bool
	for _, id := range ids {
		r := rune(id[0])
		upper = upper || unicode.IsUpper(r)
		lower = lower || unicode.IsLower(r)
	}
	return upper && lower
}
