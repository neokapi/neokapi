package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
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
	deps := &WorkerDeps{ContentStore: cs}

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
		keepUndeclaredProperties(ctx, deps, project, stream, item, arriving, []string{"level"})
		require.NoError(t, cs.StoreBlocksForItem(ctx, project, stream, item, arriving))
		return clientHash
	}
	serverHash := func() string {
		var content, context, revision string
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT content_hash, context_hash, source_revision FROM blocks WHERE project_id=$1 AND source_id='p1'`,
			project).Scan(&content, &context, &revision))
		return model.ComputeRecordHash(content, context, revision)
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

// A producer cannot mark a block settled. A pushed block that carries the
// settle stamp is stored without it, whether or not the item holds the block
// already, and its hash is the one a producer without the stamp computes.
func TestPushDropsASettleStampTheClientSent(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()
	const project, stream, item = "p-forged", "main", "docs/guide.md"
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID: project, Name: "Forged", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "ws-1",
	}))
	require.NoError(t, cs.StoreItem(ctx, project, stream, &store.Item{Name: item, Format: "markdown", ItemType: "file"}))
	deps := &WorkerDeps{ContentStore: cs}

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

	// Once for a new item, where there is no stored row to merge with, and
	// once more over the stored row.
	for range 2 {
		arriving := []*model.Block{block("r:0000000000000000")}
		keepUndeclaredProperties(ctx, deps, project, stream, item, arriving, []string{"level"})
		require.NoError(t, cs.StoreBlocksForItem(ctx, project, stream, item, arriving))

		rows, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: project, Stream: stream, ItemName: item})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.NotContains(t, rows[0].Block.Properties, store.PropSettledRevision)
		assert.Equal(t, honest, model.ComputeRecordHash(rows[0].ContentHash, rows[0].ContextHash, rows[0].SourceRevision))
	}
}
