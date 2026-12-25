package structure

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/internal/testutil/tabletest"
	"github.com/neokapi/neokapi/core/model"
)

// A row that leaves a column out keeps the texts after it in their columns.
func TestTableToParts_KeepsTheEmptyCells(t *testing.T) {
	cell := func(id, text string) Cell { return Cell{Blocks: []*model.Block{model.NewBlock(id, text)}} }
	n := 0
	parts := TableToParts(&Table{Rows: [][]Cell{
		{{}, cell("a", "Name"), cell("b", "Phone")},
		{cell("c", "Ada"), {}, cell("d", "555")},
	}}, &n)
	assert.Equal(t, []tabletest.Table{{"- | Name | Phone", "Ada | - | 555"}}, tabletest.FromGroups(parts))
}

// A region of a sheet is a table of its own: it begins in its own first column,
// wherever in the sheet that is.
func TestSpreadsheetGridToTables_BeginsWhereItsRegionDoes(t *testing.T) {
	grid := model.NewGrid(6)
	at := func(id, text, ref string, column, row int) *model.Part {
		b := gridBlock(id, text, ref, "", column, row)
		grid.Place(b, row+1, column+1)
		return blockPart(b)
	}
	n := 0
	parts := SpreadsheetGridToTables([]*model.Part{
		layerStart("xl/worksheets/sheet1.xml"),
		at("a", "Name", "D3", 3, 2), at("b", "Phone", "E3", 4, 2), at("c", "Email", "F3", 5, 2),
		at("d", "Ada", "D4", 3, 3), at("e", "ada", "F4", 5, 3),
		layerEnd("xl/worksheets/sheet1.xml"),
	}, &n)
	assert.Equal(t, []tabletest.Table{{"Name | Phone | Email", "Ada | - | ada"}}, tabletest.FromGroups(parts))
}
