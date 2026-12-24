package sqlitestore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

// EachSourceText hands over the text of the translatable blocks, by item and in
// the order each document is read.
func TestEachSourceText(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	block := func(name, text string) *model.Block {
		b := model.NewBlock(name, text)
		b.Name = name
		return b
	}
	code := block("code", "the web hook code")
	code.Translatable = false
	for item, blocks := range map[string][]*model.Block{
		"b.md": {block("other", "Another file")},
		"a.md": {block("z", "First"), code, block("a", "Second")},
	} {
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "", item, blocks))
		require.NoError(t, s.SetBlockOrder(ctx, p.ID, "", item, platstore.DocumentOrderKeys(blocks)))
	}
	for _, tc := range []struct{ items, want []string }{
		{nil, []string{"a.md: First", "a.md: Second", "b.md: Another file"}},
		{[]string{"b.md", "gone.md"}, []string{"b.md: Another file"}},
		{[]string{}, nil},
	} {
		var got []string
		_, err := s.EachSourceText(ctx, platstore.SourceTextQuery{ProjectID: p.ID, Stream: "main", Items: tc.items}, func(t platstore.SourceText) error {
			got = append(got, t.ItemName+": "+t.Text)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, tc.want, got, "%v", tc.items)
	}

	mark := func() platstore.SourceMark {
		m, err := s.SourceTextMark(ctx, platstore.SourceTextQuery{ProjectID: p.ID})
		require.NoError(t, err)
		return m
	}
	before := mark()
	blocks := []*model.Block{block("z", "First"), code, block("a", "Second")}
	blocks[0].SetTargetText("fr", "Premier")
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "", "a.md", blocks))
	assert.Equal(t, before, mark(), "a translation leaves the mark")
	require.NoError(t, s.SetBlockOrder(ctx, p.ID, "", "a.md", []string{"a", "z"}))
	assert.NotEqual(t, before, mark(), "another order moves it")
}
