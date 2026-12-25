package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/registry"
)

// sheetCell is a cell of a stored worksheet: a text of its own, or one that shows
// the text named repeats again.
func sheetCell(id, name, words, nb, repeats string, row, column int) *model.Block {
	b := &model.Block{ID: id, Name: name, Type: "cell", Translatable: repeats == "", SourceLocale: "en"}
	b.SetSourceText(words)
	b.SetStructure(&model.StructureAnnotation{Role: model.RoleTableCell,
		Cell: &model.CellPosition{Table: "sheet/A1", Row: row, Column: column, Repeats: repeats}})
	b.SetGeometry(&model.GeometryAnnotation{Origin: model.OriginCellGrid, BBox: model.Rect{X: float64(column - 1), Y: float64(row - 1), W: 1, H: 1}})
	if nb != "" {
		b.SetTargetText("nb", nb)
	}
	return b
}

// A cell that repeats a text shows it in the language picked, wherever in the
// document the text stands. The name of the text comes from whoever pushed the
// workbook, so it leads to a text of the same item and stream and to nothing else.
func TestReadPassage_ACellThatRepeatsAText(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	ctx := t.Context()
	cs := s.ContentStore.(*bstore.PostgresStore)
	proj := &platstore.Project{Name: "Works", WorkspaceID: wsID, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}}
	require.NoError(t, cs.CreateProject(ctx, proj))
	require.NoError(t, cs.CreateStream(ctx, &platstore.Stream{ProjectID: proj.ID, Name: "later", Parent: "main"}))

	store := func(stream, item string, blocks ...*model.Block) {
		t.Helper()
		require.NoError(t, cs.StoreItem(ctx, proj.ID, stream, &platstore.Item{Name: item, Format: "openxml", ItemType: "file"}))
		require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, stream, item, blocks))
	}
	store("main", "works.xlsx",
		sheetCell("t1", "si[0]", "Done", "Ferdig", "", 1, 1),
		sheetCell("c1", "sheet/B2", "Done", "", "si[0]", 2, 2),
		sheetCell("c2", "sheet/B3", "Done", "", "si[7]", 3, 2),
		sheetCell("c3", "sheet/B4", "Done", "", "secret/one", 4, 2),
		sheetCell("c4", "sheet/B5", "Done", "", "si[later]", 5, 2),
		sheetCell("c5", "sheet/B6", "Done", "", "sheet/B2", 6, 2),
	)
	store("main", "secret.xlsx", sheetCell("x1", "secret/one", "Salary", "Lønn", "", 1, 1))
	store("later", "works.xlsx", sheetCell("t9", "si[later]", "Planned", "Planlagt", "", 9, 1))

	at := func(p passage.Passage) map[string]string {
		out := map[string]string{}
		for _, u := range p.Units {
			line := model.RunsText(u.Source.Runs)
			if u.Edition != nil && len(u.Edition.Runs) > 0 {
				line = model.RunsText(u.Edition.Runs)
			}
			if u.Repeats != nil {
				line += " = " + u.Repeats.Doc
			}
			out[u.Cell.Name] = line
		}
		return out
	}
	want := map[string]string{
		"A1": "Ferdig", "B2": "Ferdig = works.xlsx",
		"B3": "Done", "B4": "Done", "B5": "Done", "B6": "Done",
	}
	whole := readPassage(t, s, wsID, proj.ID, passage.Request{Ref: addressOf("works.xlsx", "", "nb"), Extent: passage.ExtentDocument})
	assert.Equal(t, want, at(whole))

	// The text is not on the page asked for.
	var cell passage.Unit
	for _, u := range whole.Units {
		if u.Cell.Name == "B2" {
			cell = u
		}
	}
	page := readPassage(t, s, wsID, proj.ID, passage.Request{
		Ref: addressOf("works.xlsx", cell.Ref.Block, "nb"), Extent: passage.ExtentDocument, Limit: 1})
	require.Len(t, page.Units, 1)
	assert.Equal(t, map[string]string{"B2": "Ferdig = works.xlsx"}, at(page))
	assert.Equal(t, cell.Repeats, page.Units[0].Repeats)
}

// The phone draws a document from its list of blocks, so the list says which text
// a cell shows again, how many cells show a text, and what the document hides or
// has on no page.
func TestHandleGetFileBlocks_SaysWhereATextStands(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	s.FormatRegistry = registry.NewFormatRegistry()
	formats.RegisterAll(s.FormatRegistry)
	ctx := t.Context()
	proj := &platstore.Project{Name: "Works", WorkspaceID: wsID, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}}
	require.NoError(t, s.ContentStore.CreateProject(ctx, proj))
	store := func(item, format string, blocks ...*model.Block) {
		t.Helper()
		require.NoError(t, s.ContentStore.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: item, Format: format, ItemType: "file"}))
		require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, proj.ID, "main", item, blocks))
		require.NoError(t, s.ContentStore.SetBlockOrder(ctx, proj.ID, "main", item, platstore.DocumentOrderKeys(blocks)))
	}
	first := sheetCell("t1", "si[0]", "Done", "Ferdig", "", 1, 1)
	st, _ := first.Structure()
	st.Cell.Others = 1
	first.StampTargetProvenance("nb", model.TargetStatusDraft, model.Origin{})
	again := sheetCell("c1", "sheet/B2", "Done", "", "si[0]", 2, 2)
	again.SetVisibility(model.VisibilityHidden)
	leftover := &model.Block{ID: "x1", Name: "si[1]", Translatable: true, SourceLocale: "en"}
	leftover.SetSourceText("Planned")
	leftover.SetLayoutLayer(model.LayerMetadata)
	store("works.xlsx", "openxml", again, first, leftover)
	value := &model.Block{ID: "v1", Name: "errors.timeout", Translatable: true, SourceLocale: "en"}
	value.SetSourceText("Timed out")
	store("en.json", "json", value)

	type stands struct {
		Role, Repeats   string
		Others          int
		Hidden, Outside bool
	}
	got, shown := map[string]stands{}, map[string]BlockTargetInfo{}
	for _, item := range []string{"works.xlsx", "en.json"} {
		for _, b := range servedBlocks(t, s, proj.ID, item) {
			got[b.Name], shown[b.Name] = stands{b.Role, b.Repeats, b.Others, b.Hidden, b.Outside}, b.Targets["nb"]
		}
	}
	assert.Equal(t, map[string]stands{
		"si[0]":          {Role: "cell", Others: 1},
		"sheet/B2":       {Role: "cell", Repeats: "si[0]", Hidden: true},
		"si[1]":          {Role: "paragraph", Outside: true},
		"errors.timeout": {Role: "text"},
	}, got)

	// A cell has the words of its text, and the text alone has a status. The text
	// need not be on the page that the cell is on.
	assert.Equal(t, "Ferdig", shown["si[0]"].Text)
	assert.NotEmpty(t, shown["si[0]"].Status)
	assert.Equal(t, BlockTargetInfo{Text: "Ferdig"}, shown["sheet/B2"])
	page := servedBlocks(t, s, proj.ID, "works.xlsx&limit=1")
	require.Len(t, page, 1)
	assert.Equal(t, "sheet/B2", page[0].Name)
	assert.Equal(t, BlockTargetInfo{Text: "Ferdig"}, page[0].Targets["nb"])
}
