package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A producer cannot set the venue's own property keys, whichever write stores
// its blocks: the store's two block writes, alone or inside a push's
// transaction. A block that names the settle stamp or the source status as a
// property is stored without them, with the status and the hash of the same
// block sent without them. The venue's own write-back keeps the stamp.
func TestProducerWritesDropVenueOwnedProperties(t *testing.T) {
	writes := map[string]func(ctx context.Context, s *PostgresStore, projectID, item string, blocks []*model.Block) error{
		"StoreBlocksForItem": func(ctx context.Context, s *PostgresStore, projectID, item string, blocks []*model.Block) error {
			return s.StoreBlocksForItem(ctx, projectID, "main", item, blocks)
		},
		"StoreBlocks": func(ctx context.Context, s *PostgresStore, projectID, _ string, blocks []*model.Block) error {
			return s.StoreBlocks(ctx, projectID, "main", blocks)
		},
		"a push's StoreBlocksForItem": func(ctx context.Context, s *PostgresStore, projectID, item string, blocks []*model.Block) error {
			return s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
				return tx.StoreBlocksForItem(ctx, projectID, "main", item, blocks)
			})
		},
		"a push's StoreBlocks": func(ctx context.Context, s *PostgresStore, projectID, _ string, blocks []*model.Block) error {
			return s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
				return tx.StoreBlocks(ctx, projectID, "main", blocks)
			})
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := t.Context()
			p := createTestProject(t, s)
			const item = "en.json"
			require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: item, Format: "json"}))

			block := func(claims bool) *model.Block {
				b := model.NewBlock("k", "Hello")
				b.Properties = map[string]string{"level": "2"}
				if claims {
					b.Properties[platstore.PropSettledRevision] = "r:0000000000000000"
					b.Properties[platstore.PropSourceStatus] = string(model.SourceStatusEstablished)
				}
				return b
			}
			plainHash := venue.RecordHash(block(false), model.LocaleEnglish)

			stored := func() *venue.StoredBlock {
				rows, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main", Limit: 10})
				require.NoError(t, err)
				require.Len(t, rows, 1)
				return rows[0]
			}
			assertAsRead := func() {
				row := stored()
				assert.Equal(t, map[string]string{"level": "2"}, row.Block.Properties)
				src, _ := row.Block.Edition(row.Block.Authoritative(model.AuthorityPolicy{}))
				assert.Empty(t, src.Status, "naming the status property sets no source status")
				assert.Equal(t, plainHash, model.ComputeRecordHash(row.ContentHash, row.ContextHash, row.SourceRevision))
			}

			// A new row.
			require.NoError(t, write(ctx, s, p.ID, item, []*model.Block{block(true)}))
			assertAsRead()

			// The venue stamps the stored row through its own write, which
			// keeps the stamp.
			row := stored()
			row.Block.Properties[platstore.PropSettledRevision] = row.SourceRevision
			res, err := s.WriteBackBlocks(ctx, p.ID, "main", []*venue.StoredBlock{row})
			require.NoError(t, err)
			require.Equal(t, 1, res.Written)
			require.Equal(t, row.SourceRevision, stored().Block.Properties[platstore.PropSettledRevision])

			// A stored row: the producer's write of the same block over it.
			again := block(true)
			again.ID = stored().ID
			require.NoError(t, write(ctx, s, p.ID, item, []*model.Block{again}))
			assertAsRead()
		})
	}
}
