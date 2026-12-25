package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

// A text changed on main, on a stream that is merged, and on main again says
// before each change what it said until then.
func TestPushedTexts_AcrossAMerge(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	p := &platstore.Project{Name: "Merge", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}}
	require.NoError(t, s.CreateProject(t.Context(), p))
	require.NoError(t, s.StoreItem(t.Context(), p.ID, "main", &platstore.Item{Name: "a.md", Format: "markdown", ItemType: "file"}))

	// write pushes one wording of the text and of its translation, and says when.
	write := func(stream, push, source, target string) (since, until time.Time) {
		t.Helper()
		ctx := WithChangeContext(t.Context(), ChangeContext{Actor: "u-" + push, CorrelationID: push})
		b := &model.Block{ID: "one", Name: "one", Translatable: true}
		b.SetSourceText(source)
		b.SetTargetText("fr", target)
		b.StampTargetProvenance("fr", model.TargetStatusTranslated, model.Origin{Kind: model.OriginHuman})
		since = time.Now().UTC()
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, stream, "a.md", []*model.Block{b}))
		return since, time.Now().UTC()
	}
	write("main", "first", "One.", "Un.")
	secondFrom, secondTo := write("main", "second", "Two.", "Deux.")
	require.NoError(t, s.CreateStream(t.Context(), &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	thirdFrom, thirdTo := write("draft", "third", "Three.", "Trois.")
	fourthFrom, fourthTo := write("draft", "fourth", "Four.", "Quatre.")
	_, err = s.MergeStream(t.Context(), p.ID, "draft", platstore.MergeOptions{})
	require.NoError(t, err)
	fifthFrom, fifthTo := write("main", "fifth", "Five.", "Cinq.")

	blocks, err := s.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: p.ID, Stream: "main", ItemName: "a.md"})
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	id := blocks[0].Block.ID

	type wording struct{ source, text, was string }
	worked := func(author string, locale string, since, until time.Time) wording {
		t.Helper()
		got, err := s.WorkedTexts(t.Context(), []platstore.WorkedTextRef{{
			ProjectID: p.ID, Stream: "main", BlockID: id, Locale: locale, Author: author, Since: since, Until: until,
		}})
		require.NoError(t, err)
		require.Len(t, got, 1)
		return wording{model.RunsText(got[0].Source), model.RunsText(got[0].Text), model.RunsText(got[0].Was)}
	}
	assert.Equal(t, wording{"Two.", "", "One."}, worked("u-second", "", secondFrom, secondTo))
	assert.Equal(t, wording{"Three.", "", "Two."}, worked("u-third", "", thirdFrom, thirdTo))
	assert.Equal(t, wording{"Four.", "", "Three."}, worked("u-fourth", "", fourthFrom, fourthTo))
	assert.Equal(t, wording{"Five.", "", "Four."}, worked("u-fifth", "", fifthFrom, fifthTo))

	assert.Equal(t, "Deux.", worked("u-second", "fr", secondFrom, secondTo).text)
	assert.Equal(t, "Un.", worked("u-second", "fr", secondFrom, secondTo).was)
	assert.Equal(t, "Trois.", worked("u-third", "fr", thirdFrom, thirdTo).text)
	assert.Equal(t, "Deux.", worked("u-third", "fr", thirdFrom, thirdTo).was)
	assert.Equal(t, "Cinq.", worked("u-fifth", "fr", fifthFrom, fifthTo).text)
	assert.Equal(t, "Quatre.", worked("u-fifth", "fr", fifthFrom, fifthTo).was)

	pushed := func(push string) wording {
		t.Helper()
		got, err := s.PushedTexts(t.Context(), []platstore.PushRef{{ProjectID: p.ID, Stream: "main", CorrelationID: push}}, 3, nil)
		require.NoError(t, err)
		require.Len(t, got, 1)
		return wording{model.RunsText(got[0].Source), model.RunsText(got[0].Text), model.RunsText(got[0].Was)}
	}
	assert.Equal(t, wording{"One.", "", ""}, pushed("first"))
	assert.Equal(t, wording{"Two.", "", "One."}, pushed("second"))
	assert.Equal(t, wording{"Five.", "", "Four."}, pushed("fifth"))
}
