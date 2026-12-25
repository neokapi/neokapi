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

// A connector's fetch, or an upload, reads a whole file again though one of its
// texts changed. The approval of each text that is the same stays, and the one
// of the changed text ends.
func TestReplaceItemBlocksKeepsTheApprovalsOfTheTextsThatStay(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	const item = "guide"
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: item, Format: "html"}))
	fetch := func(texts ...string) {
		t.Helper()
		var blocks []*model.Block
		for i, text := range texts {
			b := model.NewBlock(string(rune('a'+i)), text)
			b.Name = b.ID
			blocks = append(blocks, b)
		}
		_, err := s.ReplaceItemBlocks(ctx, p.ID, "main", item, blocks)
		require.NoError(t, err)
	}
	statuses := func(change func(b *model.Block)) map[string]model.SourceStatus {
		t.Helper()
		rows, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main", ItemName: item})
		require.NoError(t, err)
		out := map[string]model.SourceStatus{}
		for _, row := range rows {
			if change != nil {
				_, err := s.UpdateBlock(ctx, p.ID, "main", row.ID, func(sb *venue.StoredBlock) error {
					change(sb.Block)
					return nil
				})
				require.NoError(t, err)
			}
			src, _ := row.Block.Edition(row.Block.Authoritative(model.AuthorityPolicy{}))
			out[row.Block.SourceText()] = model.SourceStatus(src.Status)
		}
		return out
	}

	fetch("Sign in.", "Sign out.")
	statuses(func(b *model.Block) {
		b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
	})
	fetch("Sign in.", "Log out.", "Help.")
	assert.Equal(t, map[string]model.SourceStatus{
		"Sign in.": model.SourceStatusEstablished, "Log out.": model.SourceStatusNew, "Help.": model.SourceStatusNew,
	}, statuses(nil))
}
