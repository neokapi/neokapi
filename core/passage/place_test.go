package passage_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// A place is said in words a reader of the document knows. The name a reader
// gives a block is a program's address, and reaches nobody unless the format
// names its texts by key.
func TestPlaceOf(t *testing.T) {
	heading := []model.Run{{Text: &model.TextRun{Text: "Prices"}}}
	block := func(name string, set func(*model.Block)) *model.Block {
		b := model.NewBlock("tu1", "Crane")
		b.Name = name
		if set != nil {
			set(b)
		}
		return b
	}
	cell := func(row, column int, origin string) func(*model.Block) {
		return func(b *model.Block) {
			b.SetStructure(&model.StructureAnnotation{Role: model.RoleTableCell, Cell: &model.CellPosition{Table: "t", Row: row, Column: column}})
			b.SetGeometry(&model.GeometryAnnotation{Origin: origin, BBox: model.Rect{X: float64(column - 1), Y: float64(row - 1), W: 1, H: 1}})
		}
	}
	for _, tt := range []struct {
		name  string
		block *model.Block
		keyed bool
		want  passage.Place
	}{
		{"a cell of a worksheet", block("xl/sharedStrings.xml/si[0]", cell(4, 2, model.OriginCellGrid)), false, passage.Place{Title: "Prices", Cell: "B4"}},
		{"a cell at the last letter", block("xl/sharedStrings.xml/si[1]", cell(1, 26, model.OriginCellGrid)), false, passage.Place{Title: "Prices", Cell: "Z1"}},
		{"a cell past the last letter", block("xl/sharedStrings.xml/si[1]", cell(1, 27, model.OriginCellGrid)), false, passage.Place{Title: "Prices", Cell: "AA1"}},
		{"the last column of all", block("xl/sharedStrings.xml/si[2]", cell(1, model.MaxTableColumns, model.OriginCellGrid)), false, passage.Place{Title: "Prices", Cell: "XFD1"}},
		{"a cell of a page's table", block("timetable/prices/table/row#2/cell#3", cell(2, 3, "")), false, passage.Place{Title: "Prices"}},
		{"a paragraph", block("timetable/prices/p", nil), false, passage.Place{Title: "Prices"}},
		{"a heading", block("timetable/h", func(b *model.Block) { b.Type = "heading" }), false, passage.Place{}},
		{"a property of the file", block("docProps/core.xml/title", func(b *model.Block) {
			b.SetStructure(&model.StructureAnnotation{Layer: model.LayerMetadata})
		}), false, passage.Place{}},
		{"a text of a catalog", block("fares.adult", nil), true, passage.Place{Title: "Prices", Key: "fares.adult"}},
		{"a string of a component", block("FareCard.title", func(b *model.Block) { b.Properties["component"] = "FareCard" }), false, passage.Place{Title: "FareCard"}},
	} {
		t.Run(tt.name, func(t *testing.T) { assert.Equal(t, tt.want, passage.PlaceOf(tt.block, heading, tt.keyed)) })
	}
}

func TestReadNames(t *testing.T) {
	b := model.NewBlock("tu1", "Crane")
	b.Name = "xl/sharedStrings.xml/si[0]"
	for keyed, want := range map[bool]string{false: "", true: b.Name} {
		r := &passage.Reader{Source: given{b}, Keyed: func(string) bool { return keyed }}
		p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("fares.x", "", model.EditionKey{}), Extent: passage.ExtentDocument})
		require.NoError(t, err)
		require.Len(t, p.Units, 1)
		assert.Equal(t, want, p.Units[0].Name)
	}
}
