package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A connector's fetch reads a page again and replaces the item's blocks. The
// notes people left on them stay, and a note a person removed stays removed.
func TestReplaceItemBlocksKeepsTheNotesPeopleLeft(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	const item = "guide"
	const notes = model.OverlayType("note")
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: item, Format: "html"}))
	fetch := func(text string) {
		b := model.NewBlock("p1", text)
		b.Name = "p1"
		_, err := s.ReplaceItemBlocks(ctx, p.ID, "main", item, []*model.Block{b})
		require.NoError(t, err)
	}
	held := func() *model.Block {
		rows, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main", ItemName: item})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0].Block
	}

	fetch("Sign in.")
	id := held().ID
	_, err := s.UpdateBlock(ctx, p.ID, "main", id, func(sb *venue.StoredBlock) error {
		sb.Block.AddOverlaySpan(notes, model.Span{ID: "n1", Range: model.BlockAnchor(),
			Props: map[string]string{"author": "Ana"},
			Value: &model.Notes{Items: []*model.NoteAnnotation{{Text: "Legal asked for this.", From: "Ana"}}}})
		return nil
	})
	require.NoError(t, err)

	fetch("Sign in now.")
	require.Equal(t, id, held().ID, "the block is the same one")
	require.Equal(t, "Sign in now.", held().SourceText())
	assert.NotNil(t, held().OverlaySpan(notes, "n1"), "the fetch deleted a note a person left")

	_, err = s.UpdateBlock(ctx, p.ID, "main", id, func(sb *venue.StoredBlock) error {
		sb.Block.RemoveOverlaySpan(notes, "n1")
		return nil
	})
	require.NoError(t, err)
	fetch("Sign in now.")
	assert.Nil(t, held().OverlaySpan(notes, "n1"), "a removed note came back")
}
