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
}
