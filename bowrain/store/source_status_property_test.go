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

// A block cannot set its source status by naming the status as a property,
// whichever write stores it: the store's two block writes, alone or inside a
// push's transaction. The block is stored without the key, with no status and
// with the hash of the same block sent without it.
func TestStoreBlocksDropsASourceStatusNamedAsAProperty(t *testing.T) {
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
				assert.Equal(t, plainHash, model.ComputeRecordHash(row.ContentHash, row.ContextHash, row.SourceRevision, "", true))
			}

			// A new row, and then the same block over the stored row.
			require.NoError(t, write(ctx, s, p.ID, item, []*model.Block{block(true)}))
			assertAsRead()
			again := block(true)
			again.ID = stored().ID
			require.NoError(t, write(ctx, s, p.ID, item, []*model.Block{again}))
			assertAsRead()
		})
	}
}

// The status of a block's own edition is not a property and is stored. And a
// writer that reads a row and stores it again carries the row's settle stamp:
// settlement compares it with the source the row holds, so a source changed
// under an approved status is checked again.
func TestStoreBlocksKeepsTheEditionStatusAndTheSettleStamp(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	const item = "en.json"
	b := model.NewBlock("k", "Hello")
	b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
	seedWriteBackItem(t, s, p.ID, item, b)

	row := readItemByKey(t, s, p.ID, item)["k"]
	require.NotNil(t, row)
	src, _ := row.Block.Edition(row.Block.Authoritative(model.AuthorityPolicy{}))
	require.Equal(t, model.Status(model.SourceStatusEstablished), src.Status)

	// Settlement stamps the row, and a later writer edits its source in place.
	if row.Block.Properties == nil {
		row.Block.Properties = map[string]string{}
	}
	settledAt := row.SourceRevision
	row.Block.Properties[platstore.PropSettledRevision] = settledAt
	_, err := s.WriteBackBlocks(ctx, p.ID, "main", []*venue.StoredBlock{row})
	require.NoError(t, err)

	edited := readItemByKey(t, s, p.ID, item)["k"]
	edited.Block.SetSourceText("Hello there")
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", item, []*model.Block{edited.Block}))

	after := readItemByKey(t, s, p.ID, item)["k"]
	assert.Equal(t, settledAt, after.Block.Properties[platstore.PropSettledRevision],
		"the stamp still names the source the status was settled against")
	assert.NotEqual(t, settledAt, after.SourceRevision, "which the row no longer holds")
}
