package jobs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// keyedBlock is a paragraph as a checkout reads it from a file: the reader's
// id and structural name, and the unit key the checkout resolved for it.
func keyedBlock(text string) *model.Block {
	b := &model.Block{ID: "greet", Name: "greet", Key: "u-greet", Translatable: true}
	b.SetSourceText(text)
	return b
}

// keyedRow pushes the keyed block once and returns the row the server holds.
func keyedRow(t *testing.T, deps *WorkerDeps, pid string) *venue.StoredBlock {
	t.Helper()
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(), &store.Project{ID: pid, Name: "Keyed", DefaultSourceLanguage: "en"}))
	job := uploadPush(t, deps, "job-first", pid, []*pb.SyncBlock{venue.BlockToProto(keyedBlock("Hello"), "en.json")}, nil)
	require.NoError(t, ProcessSyncPushJobForTest(t.Context(), deps, job.ID))
	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "en.json"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "u-greet", rows[0].SourceID)
	require.NotEqual(t, "greet", rows[0].ID, "the server names the row by an id of its own")
	return rows[0]
}

// webEdit changes the row's wording and sets a property no checkout reads, as
// an edit in the web editor does.
func webEdit(t *testing.T, deps *WorkerDeps, pid, rowID string) *venue.StoredBlock {
	t.Helper()
	_, err := deps.ContentStore.UpdateBlock(t.Context(), pid, "main", rowID, func(cur *venue.StoredBlock) error {
		cur.Block.SetSourceText("Hello there")
		if cur.Block.Properties == nil {
			cur.Block.Properties = map[string]string{}
		}
		cur.Block.Properties["web-note"] = "kept"
		return nil
	})
	require.NoError(t, err)
	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pid, Stream: "main", IDs: []string{rowID}})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return rows[0]
}

// A push that read a keyed block before a web edit names the hash it read.
// The server finds the row by the block's key, refuses the push as a
// conflict, and keeps the edit and its properties.
func TestAPushOverAWebEditToAKeyedBlockIsAConflict(t *testing.T) {
	deps := newTestWorkerDeps(t)
	const pid = "keyed-conflict"
	row := keyedRow(t, deps, pid)
	read := row.ContentHash
	edited := webEdit(t, deps, pid, row.ID)
	require.NotEqual(t, read, edited.ContentHash)

	sb := venue.BlockToProto(keyedBlock("Hello, world"), "en.json")
	sb.ExpectedHash = read
	job := uploadPush(t, deps, "job-stale", pid, []*pb.SyncBlock{sb}, nil)
	err := ProcessSyncPushJobForTest(t.Context(), deps, job.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflict on block")

	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "en.json"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "Hello there", rows[0].Block.SourceText())
	assert.Equal(t, "kept", rows[0].Block.Properties["web-note"])
}

// A push of a keyed block keeps the properties of its row that the push does
// not declare, found by the block's key.
func TestAPushKeepsTheUndeclaredPropertiesOfAKeyedBlock(t *testing.T) {
	deps := newTestWorkerDeps(t)
	const pid = "keyed-properties"
	row := keyedRow(t, deps, pid)
	edited := webEdit(t, deps, pid, row.ID)

	sb := venue.BlockToProto(keyedBlock("Hello, world"), "en.json")
	sb.ExpectedHash = edited.ContentHash
	job := uploadPush(t, deps, "job-current", pid, []*pb.SyncBlock{sb}, map[string]any{"block_property_keys": []string{"level"}})
	require.NoError(t, ProcessSyncPushJobForTest(t.Context(), deps, job.ID))

	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "en.json"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "Hello, world", rows[0].Block.SourceText())
	assert.Equal(t, "kept", rows[0].Block.Properties["web-note"])
}

// editBeforeTheTransition makes a web edit to the row after the push has been
// staged and before its transaction opens.
func editBeforeTheTransition(t *testing.T, deps *WorkerDeps, pid, rowID string) {
	t.Helper()
	deps.PushTransition = func(ctx context.Context, fn func(PushStores) error) error {
		webEdit(t, deps, pid, rowID)
		return deps.ContentStore.(store.PushApplyStore).ApplyPush(ctx, func(tx store.PushApplier) error {
			return fn(PushStores{Content: tx})
		})
	}
}

// A web edit that lands after the push was staged and before its transaction
// is seen by the push: the push that read the row before it is refused, and
// the edit and its property stay.
func TestAWebEditBetweenStagingAndTheTransactionIsAConflict(t *testing.T) {
	deps := newTestWorkerDeps(t)
	const pid = "keyed-late-conflict"
	row := keyedRow(t, deps, pid)
	editBeforeTheTransition(t, deps, pid, row.ID)

	sb := venue.BlockToProto(keyedBlock("Hello, world"), "en.json")
	sb.ExpectedHash = row.ContentHash
	job := uploadPush(t, deps, "job-late", pid, []*pb.SyncBlock{sb}, nil)
	err := ProcessSyncPushJobForTest(t.Context(), deps, job.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflict on block")

	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "en.json"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "Hello there", rows[0].Block.SourceText())
	assert.Equal(t, "kept", rows[0].Block.Properties["web-note"])
}

// A property a web edit sets after the push was staged and before its
// transaction is one the push does not declare, and it stays. The push's own
// property and its text land.
func TestAPropertySetBetweenStagingAndTheTransactionIsKept(t *testing.T) {
	row := pushOverALateEdit(t, "keyed-late-properties", func(cur *venue.StoredBlock) {
		cur.Block.Properties = map[string]string{"web-note": "kept"}
	})
	assert.Equal(t, "Hello, world", row.Block.SourceText())
	assert.Equal(t, "kept", row.Block.Properties["web-note"])
	assert.Equal(t, "2", row.Block.Properties["level"])
}

// A text a web edit corrects in that moment stays like one corrected before the
// push, and the two texts are a conflict. The rest of the block is merged as
// ever.
func TestATextCorrectedBetweenStagingAndTheTransactionIsKept(t *testing.T) {
	row := pushOverALateEdit(t, "keyed-late-text", func(cur *venue.StoredBlock) {
		cur.Block.SetSourceText("Hello there")
		cur.Block.Properties = map[string]string{"web-note": "kept"}
	})
	assert.Equal(t, "Hello there", row.Block.SourceText())
	assert.Equal(t, "kept", row.Block.Properties["web-note"])
	assert.Equal(t, "2", row.Block.Properties["level"])
}

// pushOverALateEdit pushes a new text and the property level of the keyed block,
// with a web edit of its row between the staging and the transaction, and
// returns the row the server holds afterwards.
func pushOverALateEdit(t *testing.T, pid string, edit func(*venue.StoredBlock)) *venue.StoredBlock {
	t.Helper()
	deps := newTestWorkerDeps(t)
	held := keyedRow(t, deps, pid)
	deps.PushTransition = func(ctx context.Context, fn func(PushStores) error) error {
		_, err := deps.ContentStore.UpdateBlock(ctx, pid, "main", held.ID, func(cur *venue.StoredBlock) error {
			edit(cur)
			return nil
		})
		require.NoError(t, err)
		return deps.ContentStore.(store.PushApplyStore).ApplyPush(ctx, func(tx store.PushApplier) error {
			return fn(PushStores{Content: tx})
		})
	}
	pushed := keyedBlock("Hello, world")
	pushed.Properties = map[string]string{"level": "2"}
	job := uploadPush(t, deps, "job-late", pid, []*pb.SyncBlock{venue.BlockToProto(pushed, "en.json")},
		map[string]any{"block_property_keys": []string{"level"}})
	require.NoError(t, ProcessSyncPushJobForTest(t.Context(), deps, job.ID))

	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "en.json"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return rows[0]
}
