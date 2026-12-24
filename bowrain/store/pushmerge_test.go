package store

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// bases reads what the files of a stream last pushed, by the key of the block.
func bases(t *testing.T, s *PostgresStore, projectID, stream string) map[string]platstore.BlockHashRow {
	t.Helper()
	rows, err := s.ListBlockHashes(t.Context(), projectID, stream)
	require.NoError(t, err)
	out := map[string]platstore.BlockHashRow{}
	for _, r := range rows {
		out[r.Key()] = r
	}
	return out
}

// correctSource changes a block's source as an edit on the server does.
func correctSource(t *testing.T, s *PostgresStore, projectID, stream, blockID, text string) {
	t.Helper()
	_, err := s.UpdateBlock(t.Context(), projectID, stream, blockID, func(cur *venue.StoredBlock) error {
		cur.Block.SetSourceText(text)
		return nil
	})
	require.NoError(t, err)
}

// A branch of the files starts from the files of the stream it branches off,
// so it starts with what they last pushed. A merge moves content and no files:
// the parent keeps what its own files pushed last, less the blocks the merge
// removed.
func TestStreams_BasesFollowTheFiles(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "guide.md", Format: "markdown"}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "guide.md",
		[]*model.Block{model.NewBlock("b1", "Hello"), model.NewBlock("b2", "Read on")}))
	stored := bases(t, s, p.ID, "main")
	require.Contains(t, stored, "b1")
	require.Contains(t, stored, "b2")
	hello, readOn := stored["b1"].ID, stored["b2"].ID
	require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		return tx.RecordPushedVersions(ctx, p.ID, "main", []platstore.PushedVersion{
			{BlockID: hello, Stored: true}, {BlockID: readOn, Stored: true},
		})
	}))
	correctSource(t, s, p.ID, "main", hello, "Hello there")

	onMain := bases(t, s, p.ID, "main")
	require.NotNil(t, onMain["b1"].Pushed)
	assert.NotEqual(t, onMain["b1"].SourceRevision, onMain["b1"].Pushed.SourceRevision)
	assert.Equal(t, onMain["b2"].SourceRevision, onMain["b2"].Pushed.SourceRevision)

	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "release", Parent: "main"}))
	assert.Equal(t, onMain["b1"].Pushed, bases(t, s, p.ID, "release")["b1"].Pushed)

	correctSource(t, s, p.ID, "release", readOn, "Read on, please")
	require.NoError(t, s.DeleteBlock(ctx, p.ID, "release", hello))
	_, err := s.MergeStream(ctx, p.ID, "release", platstore.MergeOptions{})
	require.NoError(t, err)

	merged := bases(t, s, p.ID, "main")
	require.Contains(t, merged, "b2")
	assert.Equal(t, onMain["b2"].Pushed, merged["b2"].Pushed, "main's own files still hold what they pushed")
	assert.NotEqual(t, merged["b2"].SourceRevision, merged["b2"].Pushed.SourceRevision)
	assert.Zero(t, countRows(t, s, "pushed_blocks", `project_id=$1 AND stream=$2 AND block_id=$3`, p.ID, "main", hello))
}

// A push reads the blocks it may have to settle, each for a reason of its own,
// and leaves out the ones that hold what their file last pushed.
func TestPushMerge_ReadsTheBlocksThatNeedADecision(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	keys := []string{"up-to-date", "sent", "no-base", "corrected", "gone", "conflict"}
	blocks := make([]*model.Block, len(keys))
	for i, k := range keys {
		blocks[i] = model.NewBlock(k, "The text of "+k)
	}
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "guide.md", blocks))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "other.md", []*model.Block{model.NewBlock("elsewhere", "Another file")}))
	rows := bases(t, s, p.ID, "main")
	require.Len(t, rows, len(keys)+1)
	require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		var pushed []platstore.PushedVersion
		for _, k := range keys {
			if k != "no-base" {
				pushed = append(pushed, platstore.PushedVersion{BlockID: rows[k].ID, Stored: true, Gone: k == "gone"})
			}
		}
		if err := tx.RecordPushedVersions(ctx, p.ID, "main", pushed); err != nil {
			return err
		}
		_, err := tx.OpenConflicts(ctx, p.ID, "main", "maria", "push", []platstore.PushConflict{{
			BlockID: rows["conflict"].ID, Field: platstore.ConflictSource, ServerRevision: "r:s", PushedRevision: "r:f",
		}})
		return err
	}))
	correctSource(t, s, p.ID, "main", rows["corrected"].ID, "A corrected text")

	held := func(stream string, sent ...string) map[string]platstore.HeldSource {
		t.Helper()
		out := map[string]platstore.HeldSource{}
		require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
			list, err := tx.HeldSources(ctx, p.ID, stream, []string{"guide.md"}, sent)
			for _, h := range list {
				out[h.Key()] = h
			}
			return err
		}))
		return out
	}
	got := held("main", rows["sent"].ID, rows["elsewhere"].ID)
	assert.ElementsMatch(t, []string{"sent", "no-base", "corrected", "gone", "conflict"}, slices.Collect(maps.Keys(got)))
	assert.Nil(t, got["no-base"].Pushed)
	assert.True(t, got["gone"].Gone)
	assert.NotEmpty(t, got["conflict"].Conflict)
	require.NotNil(t, got["corrected"].Pushed)
	assert.Equal(t, rows["corrected"].SourceRevision, got["corrected"].Pushed.SourceRevision)
	assert.NotContains(t, held("main"), "sent", "a push that sends nothing")

	// The blocks of an overlay are copied from main with their bases. One that
	// was corrected on main comes with the revision main holds, which is how a
	// push to the overlay tells main's correction from one made here.
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{
		ProjectID: p.ID, Name: "pr/7", Parent: "main", Kind: platstore.StreamKindOverlay,
	}))
	require.NoError(t, s.CopyItemsFromParent(ctx, p.ID, "pr/7", []string{"guide.md"}))
	over := held("pr/7")
	assert.NotContains(t, over, "up-to-date")
	require.Contains(t, over, "corrected")
	assert.Equal(t, got["corrected"].Pushed, over["corrected"].Pushed)
	assert.Equal(t, got["corrected"].SourceRevision, over["corrected"].ParentRevision)
}

// A clash is one question, asked once: the open conflict of a block follows
// the text its file pushes, and only an answer for the server's text settles
// the same two texts for a later push.
func TestPushMerge_OneOpenConflictPerBlock(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "guide.md", []*model.Block{model.NewBlock("b1", "Hello")}))

	open := func(server, pushed string) map[string]string {
		t.Helper()
		var ids map[string]string
		require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
			var err error
			ids, err = tx.OpenConflicts(ctx, p.ID, "main", "maria", "push", []platstore.PushConflict{{
				BlockID: "b1", Field: platstore.ConflictSource, ServerRevision: server, PushedRevision: pushed,
			}})
			return err
		}))
		return ids
	}
	first := open("r:s", "r:f1")
	require.Contains(t, first, "b1")
	assert.Empty(t, open("r:s", "r:f1"), "the same clash again changes nothing")
	assert.Equal(t, first, open("r:s", "r:f2"), "another text from the file updates the conflict")
	assert.Equal(t, 1, countRows(t, s, "block_conflicts", `project_id=$1`, p.ID))

	answered := func() map[platstore.AnsweredConflict]bool {
		t.Helper()
		var out map[platstore.AnsweredConflict]bool
		require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
			var err error
			out, err = tx.AnsweredConflicts(ctx, p.ID, "main", []string{"b1"})
			return err
		}))
		return out
	}
	assert.Empty(t, answered(), "an open conflict answers nothing")
	resolve := func(resolution string) {
		t.Helper()
		_, err := s.db.ExecContext(ctx,
			`UPDATE block_conflicts SET status='resolved', resolution=$2 WHERE project_id=$1`, p.ID, resolution)
		require.NoError(t, err)
	}
	for _, resolution := range []string{"pushed", "text"} {
		resolve(resolution)
		assert.Empty(t, answered(), resolution)
	}
	resolve("server")
	assert.Equal(t, map[platstore.AnsweredConflict]bool{
		{BlockID: "b1", ServerRevision: "r:s", PushedRevision: "r:f2"}: true,
	}, answered())
}
