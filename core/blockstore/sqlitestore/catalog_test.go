package sqlitestore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/kbf"
)

func placed(hash, file string, line int, kind string) *blockstore.Block {
	b := textBlock(hash, "text "+hash, nil)
	b.Properties.File, b.Properties.Line, b.Type = file, line, kbf.BlockType(kind)
	return b
}

func catalogStore(t *testing.T) blockstore.Catalog {
	t.Helper()
	store := seedStore(t, map[string][]*blockstore.Block{
		"Docs": {
			placed("d2", "docs/a.md", 3, "paragraph"),
			placed("d1", "docs/a.md", 1, "heading"),
			placed("d3", "docs/b.md", 1, "heading"),
		},
		"App": {placed("a1", "app/en.json", 0, "")},
	})
	cat, ok := store.(blockstore.Catalog)
	require.True(t, ok, "the block cache answers catalog questions")
	return cat
}

func TestCatalogCounts(t *testing.T) {
	cat := catalogStore(t)
	ctx := t.Context()

	byCollection, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByCollection})
	require.NoError(t, err)
	assert.Equal(t, []blockstore.BlockCount{
		{Collection: "App", Blocks: 1, Translatable: 1},
		{Collection: "Docs", Blocks: 3, Translatable: 3},
	}, byCollection)

	byDocument, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByDocument, Collections: []string{"Docs"}})
	require.NoError(t, err)
	assert.Equal(t, []blockstore.BlockCount{
		{Collection: "Docs", Document: "docs/a.md", Blocks: 2, Translatable: 2},
		{Collection: "Docs", Document: "docs/b.md", Blocks: 1, Translatable: 1},
	}, byDocument)

	byKind, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByKind, Collections: []string{"Docs"}})
	require.NoError(t, err)
	assert.Equal(t, []blockstore.BlockCount{
		{Kind: "heading", Blocks: 2, Translatable: 2},
		{Kind: "paragraph", Blocks: 1, Translatable: 1},
	}, byKind)

	none, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByCollection, Collections: []string{}})
	require.NoError(t, err)
	assert.Empty(t, none, "an empty collection list counts nothing")
}

func TestCatalogListsAFileInReadingOrder(t *testing.T) {
	cat := catalogStore(t)
	rows, total, err := cat.ListBlocks(t.Context(), blockstore.ListQuery{Document: "docs/a.md", Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	require.Len(t, rows, 2)
	assert.Equal(t, "d1", rows[0].Block.Hash, "line 1 reads before line 3")
	assert.Equal(t, "Docs", rows[0].Collection)

	page, total, err := cat.ListBlocks(t.Context(), blockstore.ListQuery{
		Collections: []string{"Docs"}, Kind: "heading", ByKind: true, Limit: 1, Offset: 1,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	require.Len(t, page, 1)
	assert.Equal(t, "d3", page[0].Block.Hash)

	byKey, _, err := cat.ListBlocks(t.Context(), blockstore.ListQuery{Hashes: []string{"a1"}, Limit: 1})
	require.NoError(t, err)
	require.Len(t, byKey, 1)
	assert.Equal(t, "App", byKey[0].Collection)

	_, _, err = cat.ListBlocks(t.Context(), blockstore.ListQuery{})
	assert.Error(t, err, "a catalog never returns an unbounded list")
}
