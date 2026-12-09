package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

// A replacement from a fresh read of a file (an upload, a re-read) records
// the file's order, as a push does, so a document-order listing reads the
// file as it is written rather than in the order of the minted row ids.
func TestReplaceItem_RecordsTheFilesOrder(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p1", Name: "Order", DefaultSourceLanguage: model.LocaleID("en"),
	}))
	const item = "strings.json"
	read := func(names ...string) []*model.Block {
		blocks := make([]*model.Block, 0, len(names))
		for _, name := range names {
			b := &model.Block{Name: name, Translatable: true}
			b.SetSourceText("text of " + name)
			blocks = append(blocks, b)
		}
		return blocks
	}
	listed := func() []string {
		stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{
			ProjectID: "p1", Stream: "main", ItemName: item, Order: platstore.BlockOrderDocument,
		})
		require.NoError(t, err)
		names := make([]string, len(stored))
		for i, sb := range stored {
			names[i] = sb.Block.Name
		}
		return names
	}

	replace := func(names ...string) {
		_, err := cs.ReplaceItem(ctx, "p1", "main", &platstore.Item{Name: item, Format: "json", ItemType: "file"},
			read(names...), func() string { return "" })
		require.NoError(t, err)
	}
	replace("welcome", "credits", "save", "discard", "invite", "export")
	assert.Equal(t, []string{"welcome", "credits", "save", "discard", "invite", "export"}, listed())

	replace("export", "save", "welcome", "credits", "discard", "invite")
	assert.Equal(t, []string{"export", "save", "welcome", "credits", "discard", "invite"}, listed(),
		"a read of the file in another order moves the rows it kept")
}
