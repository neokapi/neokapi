package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
)

// The same new file stored in two streams, as a pull request's overlay and
// main store it, reads to the same block keys, although each stream holds
// the file under an item row of its own. The keys are also the ones a
// producer mints for the file when the venue holds nothing of it, so a
// decision recorded against one names the block in the other.
func TestReplaceItem_MintsTheSameKeysInEveryStream(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p1", Name: "Mint", DefaultSourceLanguage: model.LocaleID("en"),
	}))
	const item = "locales/en/new.json"
	read := func() []*model.Block {
		var blocks []*model.Block
		for _, name := range []string{"title", "body", "same", "same2"} {
			b := &model.Block{Name: name, Translatable: true}
			text := "text of " + name
			if name == "same2" {
				// Identical words under another name: two blocks, two keys.
				text = "text of same"
			}
			b.SetSourceText(text)
			blocks = append(blocks, b)
		}
		return blocks
	}
	stored := func(stream string) ([]string, string) {
		_, err := cs.ReplaceItem(ctx, "p1", stream, &platstore.Item{Name: item, Format: "json", ItemType: "file"},
			read(), nil)
		require.NoError(t, err)
		it, err := cs.GetItem(ctx, "p1", stream, item)
		require.NoError(t, err)
		rows, err := cs.GetBlocks(ctx, platstore.BlockQuery{
			ProjectID: "p1", Stream: stream, ItemName: item, Order: platstore.BlockOrderDocument,
		})
		require.NoError(t, err)
		keys := make([]string, len(rows))
		for i, sb := range rows {
			keys[i] = sb.SourceID
		}
		return keys, it.ID
	}

	onMain, mainRow := stored("main")
	inOverlay, overlayRow := stored("pr/1")
	require.NotEqual(t, mainRow, overlayRow, "each stream holds the file under a row of its own")
	require.Len(t, onMain, 4)
	assert.Equal(t, onMain, inOverlay, "the same file mints the same keys in both streams")

	// A producer reading the file for the first time mints the same keys.
	blocks := read()
	docs := reconcile.Documents([]reconcile.Document{{Path: item, Blocks: blocks}}, nil)
	var produced []string
	for _, r := range reconcile.Blocks(docs[0].Key, item, blocks, nil) {
		produced = append(produced, r.Key)
	}
	assert.Equal(t, onMain, produced, "a producer and the venue mint one key for one block")

	// The file stored under another path is another document: its keys differ.
	_, err = cs.ReplaceItem(ctx, "p1", "main", &platstore.Item{Name: "locales/en/moved.json", Format: "json", ItemType: "file"},
		read(), nil)
	require.NoError(t, err)
	moved, err := cs.GetBlocks(ctx, platstore.BlockQuery{
		ProjectID: "p1", Stream: "main", ItemName: "locales/en/moved.json", Order: platstore.BlockOrderDocument,
	})
	require.NoError(t, err)
	for i, sb := range moved {
		assert.NotEqual(t, onMain[i], sb.SourceID, "a file at another path mints keys of its own")
	}
}
