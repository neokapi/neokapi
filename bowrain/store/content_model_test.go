package store

import (
	"database/sql"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

func raiseModel(t *testing.T, s *PostgresStore, projectID, stream string, epoch int) {
	t.Helper()
	require.NoError(t, s.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		return tx.RaiseContentModel(t.Context(), projectID, stream, epoch)
	}))
}

func modelOf(t *testing.T, s *PostgresStore, projectID, stream string) int {
	t.Helper()
	st, err := s.GetStream(t.Context(), projectID, stream)
	require.NoError(t, err)
	return st.ContentModel()
}

// Every project has its main stream from the start. One created before that was
// so gets it with the first content a push applies, which copies nothing.
func TestMainStream(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	ctx := t.Context()
	st, err := s.GetStream(ctx, p.ID, "main")
	require.NoError(t, err)
	assert.Empty(t, st.Parent)
	assert.Zero(t, st.ContentModel())

	seedStream(t, s, p.ID, "main", "en.json", "greeting")
	_, err = s.db.ExecContext(ctx, `DELETE FROM streams WHERE project_id=$1`, p.ID)
	require.NoError(t, err)
	raiseModel(t, s, p.ID, "main", 2)
	assert.Equal(t, 2, modelOf(t, s, p.ID, "main"))
	assert.Equal(t, 1, streamBlockCount(t, s, p.ID, "main"))

	raiseModel(t, s, p.ID, "nowhere", 2)
	_, err = s.GetStream(ctx, p.ID, "nowhere")
	require.ErrorIs(t, err, sql.ErrNoRows, "no other stream is made for a mark")
}

// The mark says what a stream holds, so it follows the content: into a branch
// when it is made, and back into the parent when the branch is merged. It never
// goes down, and a change to the stream's settings leaves it as it is.
func TestContentModel_FollowsTheContent(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	ctx := t.Context()
	seedStream(t, s, p.ID, "main", "en.json", "greeting")
	raiseModel(t, s, p.ID, "main", 3)
	raiseModel(t, s, p.ID, "main", 2)
	raiseModel(t, s, p.ID, "main", 0)
	assert.Equal(t, 3, modelOf(t, s, p.ID, "main"))

	branch := &platstore.Stream{ProjectID: p.ID, Name: "feature", Parent: "main", Properties: map[string]string{"note": "kept"}}
	require.NoError(t, s.CreateStream(ctx, branch))
	assert.Equal(t, 3, modelOf(t, s, p.ID, "feature"))
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "no parent named"}))
	assert.Equal(t, 1, streamBlockCount(t, s, p.ID, "no parent named"), "it starts as main does")
	assert.Equal(t, 3, modelOf(t, s, p.ID, "no parent named"))

	// Settings read before a push and written after it.
	stale, err := s.GetStream(ctx, p.ID, "feature")
	require.NoError(t, err)
	raiseModel(t, s, p.ID, "feature", 10)
	stale.Description = "a new description"
	require.NoError(t, s.UpdateStream(ctx, stale))
	got, err := s.GetStream(ctx, p.ID, "feature")
	require.NoError(t, err)
	assert.Equal(t, 10, got.ContentModel())
	assert.Equal(t, map[string]string{"note": "kept", venue.ContentModelEpochProperty: "10"}, got.Properties)
	assert.Equal(t, "a new description", got.Description)

	_, err = s.MergeStream(ctx, p.ID, "feature", platstore.MergeOptions{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, 3, modelOf(t, s, p.ID, "main"))
	_, err = s.MergeStream(ctx, p.ID, "feature", platstore.MergeOptions{})
	require.NoError(t, err)
	assert.Equal(t, 10, modelOf(t, s, p.ID, "main"))
}

// What this server reads from a file counts as content of its own model, on the
// stream it is stored on. A read that brings nothing leaves the mark as it is.
func TestContentModel_OfWhatTheServerReads(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	ctx := t.Context()
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "feature", Parent: "main"}))
	read := func(stream string, blocks ...*model.Block) {
		t.Helper()
		_, err := platstore.ReplaceItem(ctx, s, p.ID, stream, &platstore.Item{Name: "en.json", Format: "json"}, blocks, nil)
		require.NoError(t, err)
	}
	greeting := func() *model.Block {
		b := model.NewBlock("greeting", "Hello")
		b.Name, b.Translatable = "greeting", true
		return b
	}

	read("feature")
	assert.Zero(t, modelOf(t, s, p.ID, "feature"))
	read("feature", greeting())
	assert.Equal(t, venue.ContentModelEpoch, modelOf(t, s, p.ID, "feature"))
	assert.Zero(t, modelOf(t, s, p.ID, "main"))

	raiseModel(t, s, p.ID, "main", venue.ContentModelEpoch+1)
	read("main", greeting())
	assert.Equal(t, venue.ContentModelEpoch+1, modelOf(t, s, p.ID, "main"), "a server that is behind lowers nothing")
}

// A stored mark that is no number reads as none, in Go and in the update.
func TestContentModel_AMarkThatIsNoNumber(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	for _, held := range []string{`{"content_model_epoch":"x"}`, `{"content_model_epoch":""}`, `null`, ``} {
		_, err := s.db.ExecContext(t.Context(), `UPDATE streams SET properties=$1 WHERE project_id=$2`, held, p.ID)
		require.NoError(t, err)
		assert.Zero(t, modelOf(t, s, p.ID, "main"), strconv.Quote(held))
		raiseModel(t, s, p.ID, "main", 1)
		assert.Equal(t, 1, modelOf(t, s, p.ID, "main"), strconv.Quote(held))
	}
}
