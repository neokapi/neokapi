package server

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/registry"
)

// A card says where its text stands in words a reader of the document knows. The
// name the reader of a workbook gives a text is on no card and in no copy.
func TestReviewDeck_SaysWhereATextStands(t *testing.T) {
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
	waiting := func(id, name, words, nb string) *model.Block {
		b := &model.Block{ID: id, Name: name, Translatable: true, SourceLocale: "en"}
		b.SetSourceText(words)
		b.SetTargetText("nb", nb)
		b.SetEditionStatus(model.Variant("nb"), model.Status(model.TargetStatusDraft))
		return b
	}
	sheetName := func(id, words string) *model.Block {
		b := &model.Block{ID: id, Name: "xl/worksheets/" + id + ".xml/@name", Type: "sheet-name"}
		b.SetSourceText(words)
		b.SetStructure(&model.StructureAnnotation{Role: model.RoleHeading, Level: 2})
		return b
	}
	cell := func(id, table, words, nb string, row, column int) *model.Block {
		b := waiting(id, id, words, nb)
		b.SetStructure(&model.StructureAnnotation{Role: model.RoleTableCell, Cell: &model.CellPosition{Table: table, Row: row, Column: column}})
		b.SetGeometry(&model.GeometryAnnotation{Origin: model.OriginCellGrid, BBox: model.Rect{X: float64(column - 1), Y: float64(row - 1), W: 1, H: 1}})
		return b
	}
	book := []*model.Block{sheetName("sheet1", "Prices"), cell("si[0]", "si[0]", "Adult", "Voksen", 1, 1)}
	for row := 2; row <= passage.Reach+10; row++ {
		b := cell(fmt.Sprintf("n%d", row), "si[0]", "x", "", row, 1)
		b.Translatable = false
		book = append(book, b)
	}
	title := waiting("docProps/core.xml/title", "docProps/core.xml/title", "Fares", "Priser")
	title.SetStructure(&model.StructureAnnotation{Layer: model.LayerMetadata})
	book = append(book, cell("si[1]", "si[0]", "Child", "Barn", passage.Reach+11, 2),
		sheetName("sheet2", "Rota"), cell("si[2]", "si[2]", "Marit", "Marit", 4, 27), title)
	store("fares.xlsx", "openxml", book...)

	heading := &model.Block{ID: "h", Name: "h", Type: "heading"}
	heading.SetSourceText("Timetable")
	store("timetable.md", "markdown", heading, waiting("p", "timetable/p", "The ferry runs daily.", "Ferga går hver dag."),
		waiting("p2", "timetable/p#2", "Adult", "Voksen"))
	store("strings.json", "json", waiting("k", "fares.adult", "One way", "En vei"))

	want := map[string]passage.Place{
		"Adult":                 {Title: "Prices", Cell: "A1"},
		"Child":                 {Title: "Prices", Cell: "B91"},
		"Marit":                 {Title: "Rota", Cell: "AA4"},
		"Fares":                 {},
		"The ferry runs daily.": {Title: "Timetable"},
		"One way":               {Key: "fares.adult"},
	}
	got := map[string]passage.Place{}
	for _, c := range readDeck(t, s, wsID, proj.ID, url.Values{"locale": {"nb"}}).Cards {
		got[c.SourceText] = c.Place
		if c.SourceText == "Adult" {
			require.Len(t, c.Copies, 1)
			assert.Equal(t, passage.Place{Title: "Timetable"}, c.Copies[0].Place)
		}
	}
	assert.Equal(t, want, got)
}
