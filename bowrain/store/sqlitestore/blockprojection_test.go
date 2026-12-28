package sqlitestore

import (
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The projections answer what a block read per item answers: the same counts,
// the same words and the same hash columns in the same order.
func TestBlockProjectionsMatchBlockReads(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)

	require.NoError(t, s.StoreItem(ctx, p.ID, "", &platstore.Item{Name: "a.json", Format: "json", ItemType: "file"}))
	require.NoError(t, s.StoreItem(ctx, p.ID, "", &platstore.Item{Name: "b.json", Format: "json", ItemType: "file"}))
	skip := model.NewBlock("a3", "not counted")
	skip.Translatable = false
	skip.Properties = map[string]string{"after": "z", platstore.PropLayoutHash: "0123456789abcdef", "Quoted": `"@layout":"ff"`}
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "", "a.json", []*model.Block{
		model.NewBlock("a2", "Click here to continue"), model.NewBlock("a1", "Hello world"), skip,
	}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "", "b.json", []*model.Block{
		model.NewBlock("b1", "Settings and more settings"),
	}))
	// A row written before the word_count column is counted from its source.
	_, err := s.db.ExecContext(ctx, `UPDATE blocks SET word_count = NULL WHERE project_id = ? AND item_name = 'b.json'`, p.ID)
	require.NoError(t, err)

	totals, err := s.CountItemBlocks(ctx, p.ID, "")
	require.NoError(t, err)
	hashes, err := s.ListBlockHashes(ctx, p.ID, "")
	require.NoError(t, err)

	var fromReads []platstore.BlockHashRow
	for _, item := range []string{"a.json", "b.json"} {
		blocks, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, ItemName: item})
		require.NoError(t, err)
		words := 0
		for _, sb := range blocks {
			if sb.Block.Translatable {
				words += model.CountWords(sb.Block.SourceText())
			}
			fromReads = append(fromReads, platstore.BlockHashRow{
				ItemName: item, ID: sb.Block.ID, SourceID: sb.SourceID,
				ContentHash: sb.ContentHash, ContextHash: sb.ContextHash, SourceRevision: sb.SourceRevision,
				LayoutHash: platstore.LayoutHash(sb.Block), Translatable: sb.Block.Translatable,
			})
		}
		assert.Equal(t, platstore.ItemBlockTotals{Blocks: len(blocks), Words: words}, totals[item], item)
	}
	assert.Equal(t, 6, totals["a.json"].Words)
	assert.Equal(t, 4, totals["b.json"].Words)
	assert.Equal(t, fromReads, hashes)
	var untranslatable []string
	for _, r := range hashes {
		if !r.Translatable {
			untranslatable = append(untranslatable, r.Key())
			assert.Equal(t, "0123456789abcdef", r.LayoutHash)
		}
	}
	assert.Equal(t, []string{"a3"}, untranslatable, "the hash rows carry the translatable flag the record hash folds")
}

// The layout hash is read out of a text column. A row whose properties hold
// anything else gives none, and the rows beside it keep theirs.
func TestListBlockHashesOverDamagedProperties(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.StoreItem(ctx, p.ID, "", &platstore.Item{Name: "a.json", Format: "json", ItemType: "file"}))
	var blocks []*model.Block
	for _, id := range []string{"kept", "malformed", "empty"} {
		b := model.NewBlock(id, "Text "+id)
		b.Properties = map[string]string{platstore.PropLayoutHash: "0123456789abcdef"}
		blocks = append(blocks, b)
	}
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "", "a.json", blocks))
	for id, value := range map[string]string{"malformed": `{"@layout`, "empty": ""} {
		res, err := s.db.ExecContext(ctx, `UPDATE blocks SET properties = ? WHERE project_id = ? AND source_id = ?`, value, p.ID, id)
		require.NoError(t, err)
		n, err := res.RowsAffected()
		require.NoError(t, err)
		require.Equal(t, int64(1), n)
	}
	rows, err := s.ListBlockHashes(ctx, p.ID, "")
	require.NoError(t, err)
	got := map[string]string{}
	for _, r := range rows {
		got[r.Key()] = r.LayoutHash
	}
	assert.Equal(t, map[string]string{"kept": "0123456789abcdef", "malformed": "", "empty": ""}, got)
}

// The count per item answers what the block stats answer, for each language: a
// translation somebody emptied is none, and neither is one of a block with
// nothing to translate.
func TestItemTranslationsMatchBlockStats(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	for _, item := range []string{"a.json", "b.json", "none.json"} {
		require.NoError(t, s.StoreItem(ctx, p.ID, "", &platstore.Item{Name: item, Format: "json", ItemType: "file"}))
	}
	block := func(id, source string, targets map[model.LocaleID]string) *model.Block {
		b := model.NewBlock(id, source)
		for loc, text := range targets {
			b.SetTargetText(loc, text)
		}
		return b
	}
	kept := block("a3", "ACME", map[model.LocaleID]string{"nb": "ACME"})
	kept.Translatable = false
	emptied := block("a4", "Save", nil)
	emptied.SetTargetRuns("nb", nil)
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "", "a.json", []*model.Block{
		block("a1", "Open", map[model.LocaleID]string{"nb": "Åpne", "de": "Öffnen"}),
		block("a2", "Close", map[model.LocaleID]string{"nb": "Lukk"}),
		kept, emptied,
	}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "", "b.json", []*model.Block{
		block("b1", "Settings", map[model.LocaleID]string{"de": "Einstellungen"}),
	}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "", "none.json", []*model.Block{block("n1", "Help", nil)}))

	stats, err := s.GetBlockStats(ctx, p.ID, "")
	require.NoError(t, err)
	want := map[string]map[string]int{"nb": {}, "de": {}, "fr": {}}
	for _, row := range stats {
		for _, loc := range row.TargetLocales {
			if row.Translatable {
				want[loc][row.ItemName]++
			}
		}
	}
	assert.Equal(t, map[string]int{"a.json": 2}, want["nb"])
	assert.Equal(t, map[string]int{"a.json": 1, "b.json": 1}, want["de"])
	for loc, counts := range want {
		got, err := s.CountItemTranslations(ctx, p.ID, "", loc)
		require.NoError(t, err)
		assert.Equal(t, counts, got, loc)
	}
}
