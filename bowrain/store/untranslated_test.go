package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A text lacks a translation in a language when the stream has none for it. An
// empty one somebody left counts as a translation, a text nobody translates
// lacks none, and another stream says nothing of this one.
func TestListUntranslated(t *testing.T) {
	s, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, s.CreateProject(ctx, &platstore.Project{ID: "p1", Name: "Gaps", DefaultSourceLanguage: "en"}))
	text := func(key, words string, translations map[string]string) *model.Block {
		b := model.NewBlock(key, words)
		b.Name = key
		b.Translatable = true
		for language, wording := range translations {
			b.SetTargetText(model.LocaleID(language), wording)
		}
		return b
	}
	number := text("version", "1.4", nil)
	number.Translatable = false
	require.NoError(t, s.StoreBlocksForItem(ctx, "p1", "main", "a.json", []*model.Block{
		text("both", "Hello", map[string]string{"nb": "Hei", "fr": "Bonjour"}),
		text("one", "Read on", map[string]string{"nb": "Les videre"}),
		text("none", "The end", nil),
		text("blank", "  ", nil),
		number,
	}))
	require.NoError(t, s.StoreBlocksForItem(ctx, "p1", "main", "b.json", []*model.Block{text("emptied", "Go", map[string]string{"nb": "Gå"})}))
	rows, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p1", Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	_, err = s.UpdateBlock(ctx, "p1", "main", rows[0].ID, func(cur *venue.StoredBlock) error {
		cur.Block.SetTargetText("nb", "")
		return nil
	})
	require.NoError(t, err)

	got, err := s.ListUntranslated(ctx, "p1", "main", []string{"nb", "fr", "de", "nb"})
	require.NoError(t, err)
	assert.Equal(t, []platstore.UntranslatedUnit{
		{ItemName: "a.json", Unit: "both", Languages: []string{"de"}},
		{ItemName: "a.json", Unit: "none", Languages: []string{"nb", "fr", "de"}},
		{ItemName: "a.json", Unit: "one", Languages: []string{"fr", "de"}},
		{ItemName: "b.json", Unit: "emptied", Languages: []string{"fr", "de"}},
	}, got)

	got, err = s.ListUntranslated(ctx, "p1", "", []string{"nb"})
	require.NoError(t, err)
	assert.Equal(t, []platstore.UntranslatedUnit{{ItemName: "a.json", Unit: "none", Languages: []string{"nb"}}}, got)

	for _, languages := range [][]string{nil, {}} {
		got, err = s.ListUntranslated(ctx, "p1", "main", languages)
		require.NoError(t, err)
		assert.Empty(t, got)
	}
	got, err = s.ListUntranslated(ctx, "p1", "release", []string{"nb"})
	require.NoError(t, err)
	assert.Empty(t, got)
}
