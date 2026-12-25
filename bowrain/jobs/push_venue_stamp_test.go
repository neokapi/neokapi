package jobs

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// A push sends the blocks whose transfer hash the server does not hold. Source
// settlement stamps the revision it judged on each stored block, as a
// property. When a later push edited such a block, the push kept the stamp on
// the block it stored, the store hashed it into the block's context hash, and
// from then on the server's hash differed from the client's. The client sent
// the block again on every push, the server stored it and reset its status,
// and settlement stamped and announced it again, every night, for content
// that had not changed. The stamp stays off a pushed block, so the server
// holds the hash the client computes.
func TestPushStoresTheHashTheClientComputesForABlockSettlementStamped(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()
	const project, stream, item = "p-stamp", "main", "docs/guide.md"
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID: project, Name: "Stamp", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "ws-1",
	}))
	require.NoError(t, cs.StoreItem(ctx, project, stream, &store.Item{Name: item, Format: "markdown", ItemType: "file"}))

	// What a client reads from the file: a paragraph under a structural name,
	// which stays the same when the wording changes.
	read := func(text string) *model.Block {
		b := model.NewBlock("b1", text)
		b.Name = "p1"
		b.Type = "paragraph"
		b.Translatable = true
		b.Properties = map[string]string{"level": "2"}
		return b
	}
	// push stores one block the way the worker stages a pushed item, and
	// returns the transfer hash the client computed for it.
	push := func(text string) string {
		clientHash := venue.RecordHash(read(text), "en")
		arriving := []*model.Block{read(text)}
		held, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: project, Stream: stream, ItemName: item})
		require.NoError(t, err)
		keepUndeclaredProperties(held, arriving, []string{"level"})
		require.NoError(t, cs.StoreBlocksForItem(ctx, project, stream, item, arriving))
		return clientHash
	}
	serverHash := func() string {
		var content, context, revision string
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT content_hash, context_hash, source_revision FROM blocks WHERE project_id=$1 AND source_id='p1'`,
			project).Scan(&content, &context, &revision))
		return model.ComputeRecordHash(content, context, revision, "", true)
	}
	storedProps := func() map[string]string {
		rows, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: project, Stream: stream, ItemName: item})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0].Block.Properties
	}
	// settle stamps the stored block as source settlement does.
	settle := func() {
		rows, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: project, Stream: stream, ItemName: item})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		b := rows[0].Block
		b.Properties[store.PropSettledRevision] = rows[0].SourceRevision
		b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusWritten))
		res, err := cs.WriteBackBlocks(ctx, project, stream, rows)
		require.NoError(t, err)
		require.Equal(t, 1, res.Written)
	}

	first := push("Install the tool.")
	assert.Equal(t, first, serverHash(), "a first push stores the client's hash")
	settle()
	assert.Equal(t, first, serverHash(), "settlement leaves the hash a push compares")

	// The paragraph is edited and pushed again.
	edited := push("Install the tool first.")
	assert.Equal(t, edited, serverHash(),
		"the server holds another hash than the client computed, so the client sends this block on every push")

	// Settlement stamps the edited block, and the hash still matches, so the
	// next push of the same file sends nothing.
	settle()
	assert.Equal(t, edited, serverHash())

	// A client that sends the unchanged block all the same (a forced push)
	// stores it as a producer's block: the stamp is gone, the hash is the same,
	// and the next settle stamps it once more. That is intended. The stamp
	// records what settlement judged, and a block that was stored again is
	// judged again.
	forced := push("Install the tool first.")
	assert.Equal(t, edited, forced)
	assert.Equal(t, edited, serverHash())
	assert.NotContains(t, storedProps(), store.PropSettledRevision)
	settle()
	assert.Equal(t, edited, serverHash())
	assert.Contains(t, storedProps(), store.PropSettledRevision)
}

// The stamp comes off alone. A block's other properties stay, a block with no
// stamp is left as it is, and a block the stamp was the only property of ends
// with no properties, which is what a producer that read none sends.
func TestDropSettleStampLeavesTheOtherProperties(t *testing.T) {
	stamped := &model.Block{Properties: map[string]string{"level": "2", store.PropSettledRevision: "r:1"}}
	dropSettleStamp(stamped)
	assert.Equal(t, map[string]string{"level": "2"}, stamped.Properties)

	only := &model.Block{Properties: map[string]string{store.PropSettledRevision: "r:1"}}
	dropSettleStamp(only)
	assert.Nil(t, only.Properties)

	plain := &model.Block{Properties: map[string]string{"level": "2"}}
	dropSettleStamp(plain)
	assert.Equal(t, map[string]string{"level": "2"}, plain.Properties)

	none := &model.Block{}
	dropSettleStamp(none)
	assert.Nil(t, none.Properties)
}

// A producer cannot mark a block settled. A pushed block that carries the
// settle stamp is stored without it on every path a push takes: with an item
// name and without one, as a new row and over a stored row the venue has
// stamped. Its hash is the one a producer without the stamp computes. Each case
// runs the worker's own push job, from the uploaded chunk to the stored row.
func TestPushDropsASettleStampTheClientSent(t *testing.T) {
	cases := []struct {
		name string
		item string
	}{
		{name: "a block with an item", item: "docs/guide.md"},
		{name: "a block without an item", item: ""},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deps := newTestWorkerDeps(t)
			ctx := t.Context()
			cs := deps.ContentStore
			project := fmt.Sprintf("p-forged-%d", i)
			const stream = "main"
			require.NoError(t, cs.CreateProject(ctx, &store.Project{
				ID: project, Name: "Forged", DefaultSourceLanguage: "en",
				TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "ws-1",
			}))

			block := func(stamp string) *model.Block {
				b := model.NewBlock("b1", "Install the tool.")
				b.Name = "p1"
				b.Type = "paragraph"
				b.Translatable = true
				b.Properties = map[string]string{"level": "2"}
				if stamp != "" {
					b.Properties[store.PropSettledRevision] = stamp
				}
				return b
			}
			honest := venue.RecordHash(block(""), "en")

			stored := func() *venue.StoredBlock {
				rows, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: project, Stream: stream})
				require.NoError(t, err)
				require.Len(t, rows, 1)
				return rows[0]
			}
			push := func(jobID string) {
				sent := venue.BlockToProto(block("r:0000000000000000"), tc.item)
				require.Contains(t, sent.Properties, store.PropSettledRevision, "the chunk carries the stamp")
				job := uploadPush(t, deps, jobID, project, []*pb.SyncBlock{sent},
					map[string]any{"block_property_keys": []string{"level"}})
				require.NoError(t, ProcessSyncPushJobForTest(ctx, deps, job.ID))
			}
			// assertStoredAsRead checks the stored row holds what the producer
			// read, with the settle stamp the venue wrote (none for a new row)
			// and never the one the push carried.
			assertStoredAsRead := func(venueStamp string) {
				row := stored()
				assert.Equal(t, tc.item, row.ItemName)
				if venueStamp == "" {
					assert.NotContains(t, row.Block.Properties, store.PropSettledRevision)
				} else {
					assert.Equal(t, venueStamp, row.Block.Properties[store.PropSettledRevision])
				}
				assert.Equal(t, "2", row.Block.Properties["level"], "the properties the producer read are stored")
				assert.Equal(t, honest, model.ComputeRecordHash(row.ContentHash, row.ContextHash, row.SourceRevision, "", true))
			}

			// A new row: nothing is stored to merge with.
			push(fmt.Sprintf("job-forged-%d-new", i))
			assertStoredAsRead("")

			// The venue settles the stored row and stamps it, as source
			// settlement does.
			row := stored()
			row.Block.Properties[store.PropSettledRevision] = row.SourceRevision
			res, err := cs.WriteBackBlocks(ctx, project, stream, []*venue.StoredBlock{row})
			require.NoError(t, err)
			require.Equal(t, 1, res.Written)
			require.Equal(t, row.SourceRevision, stored().Block.Properties[store.PropSettledRevision],
				"the venue's own stamp is stored")

			// A stored row: the push carries a stamp of its own choosing over
			// the row the venue stamped. The block is otherwise the one the
			// venue holds, so the push writes nothing, and the row keeps the
			// venue's stamp rather than taking the push's.
			venueStamp := row.SourceRevision
			push(fmt.Sprintf("job-forged-%d-stored", i))
			assertStoredAsRead(venueStamp)

			// The same forged stamp on an edited block: the block is written,
			// as the producer read it, and neither stamp is stored.
			edited := block("r:0000000000000000")
			edited.SetSourceText("Install the tool first.")
			job := uploadPush(t, deps, fmt.Sprintf("job-forged-%d-edited", i), project,
				[]*pb.SyncBlock{venue.BlockToProto(edited, tc.item)},
				map[string]any{"block_property_keys": []string{"level"}})
			require.NoError(t, ProcessSyncPushJobForTest(ctx, deps, job.ID))
			row = stored()
			assert.NotContains(t, row.Block.Properties, store.PropSettledRevision)
			assert.Equal(t, "Install the tool first.", row.Block.SourceText())
		})
	}
}
