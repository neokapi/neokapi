package sqlitestore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

// The SQLite store keeps the rule the PostgreSQL store keeps: a block a
// producer hands to StoreBlocks or StoreBlocksForItem is stored without the
// venue's own property keys.
func TestProducerWritesDropVenueOwnedProperties(t *testing.T) {
	for _, withItem := range []bool{true, false} {
		s := newTestStore(t)
		ctx := t.Context()
		p := createTestProject(t, s)
		const item = "en.json"
		require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: item, Format: "json"}))

		b := model.NewBlock("k", "Hello")
		b.Properties = map[string]string{
			"level":                       "2",
			platstore.PropSettledRevision: "r:0000000000000000",
			platstore.PropSourceStatus:    string(model.SourceStatusEstablished),
		}
		if withItem {
			require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", item, []*model.Block{b}))
		} else {
			require.NoError(t, s.StoreBlocks(ctx, p.ID, "main", []*model.Block{b}))
		}

		rows, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main", Limit: 10})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, map[string]string{"level": "2"}, rows[0].Block.Properties)
		src, _ := rows[0].Block.Edition(rows[0].Block.Authoritative(model.AuthorityPolicy{}))
		assert.Empty(t, src.Status, "naming the status property sets no source status")
	}
}
