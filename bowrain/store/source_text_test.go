package store

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

// EachSourceText hands over the text of every translatable block of one stream,
// as model.RunsText reads it, by item and in the order each document is read.
func TestEachSourceText(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "Texts", DefaultSourceLanguage: "en"}
	require.NoError(t, s.CreateProject(ctx, p))
	text := func(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }
	plural := []model.Run{{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
		"one": {text("one hook")}, "other": {text("many hooks")},
	}}}}
	coded := []model.Run{
		text("Send the web "), {PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "<b>"}}, text("hook"),
		{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "</b>"}},
		{Ph: &model.PlaceholderRun{ID: "2", Type: "jsx:var", Data: "{when}", Equiv: "when"}},
	}
	block := func(id string, runs []model.Run) *model.Block {
		b := model.NewRunsBlock("", runs)
		b.ID, b.Name, b.Translatable = id, "name of "+id, true
		return b
	}
	code := block("code", []model.Run{text("the web hook code")})
	code.Translatable = false
	store := func(stream, item string, blocks ...*model.Block) {
		require.NoError(t, s.StoreItem(ctx, p.ID, stream, &platstore.Item{Name: item, Format: "markdown"}))
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, stream, item, blocks))
		require.NoError(t, s.SetBlockOrder(ctx, p.ID, stream, item, platstore.DocumentOrderKeys(blocks)))
	}
	store("main", "b.md", block("other", []model.Run{text("Another file")}))
	store("main", "a.md", block("z", coded), code, block("a", plural), block("m", []model.Run{text(`Say "<b>" & go`)}))
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "spring", Parent: "main"}))
	store("spring", "a.md", block("new", []model.Run{text("On another stream")}))

	var got []platstore.SourceText
	require.NoError(t, s.EachSourceText(ctx, platstore.SourceTextQuery{ProjectID: p.ID}, func(t platstore.SourceText) error {
		got = append(got, t)
		return nil
	}))
	want := []platstore.SourceText{
		{ItemName: "a.md", SourceID: "name of z", Name: "name of z", Text: model.RunsText(coded)},
		{ItemName: "a.md", SourceID: "name of a", Name: "name of a", Text: model.RunsText(plural)},
		{ItemName: "a.md", SourceID: "name of m", Name: "name of m", Text: `Say "<b>" & go`},
		{ItemName: "b.md", SourceID: "name of other", Name: "name of other", Text: "Another file"},
	}
	for i := range got {
		assert.NotEmpty(t, got[i].ID)
		got[i].ID = ""
	}
	assert.Equal(t, want, got)

	for _, tc := range []struct {
		stream      string
		items, want []string
	}{
		{"main", []string{"b.md", "gone.md"}, []string{"Another file"}},
		{"main", []string{}, nil},
		{"spring", []string{"a.md"}, []string{model.RunsText(coded), model.RunsText(plural), `Say "<b>" & go`, "On another stream"}},
	} {
		var texts []string
		require.NoError(t, s.EachSourceText(ctx, platstore.SourceTextQuery{ProjectID: p.ID, Stream: tc.stream, Items: tc.items}, func(t platstore.SourceText) error {
			texts = append(texts, t.Text)
			return nil
		}))
		assert.ElementsMatch(t, tc.want, texts, "%s %v", tc.stream, tc.items)
	}

	calls, enough := 0, errors.New("enough")
	require.ErrorIs(t, s.EachSourceText(ctx, platstore.SourceTextQuery{ProjectID: p.ID, Stream: "main"}, func(platstore.SourceText) error { calls++; return enough }), enough)
	assert.Equal(t, 1, calls, "an error ends the read")
}
