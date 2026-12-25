package doclang

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
)

// The writer walks the cells of a row and not the columns of the table. The steps
// are counted, because a time depends on the machine.
func TestOTSLRows_WorkFollowsTheCells(t *testing.T) {
	const huge = 1 << 30
	table := func(columns, cells, rows int, cell model.StructureAnnotation) projection.Table {
		grid := model.NewGrid(columns)
		parts := []*model.Part{{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: "t", Type: model.RoleTable, Properties: grid.Properties()}}}
		row := func(n int) {
			parts = append(parts, &model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{Type: "table-row"}})
			for range n {
				b := model.NewBlock("b", "x")
				s := cell
				b.SetStructure(&s)
				parts = append(parts, &model.Part{Type: model.PartBlock, Resource: b})
			}
			parts = append(parts, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{}})
		}
		row(cells)
		for range rows {
			row(0)
		}
		parts = append(parts, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{}})
		_, assembled := projection.AssembleTable(parts, 0)
		return assembled
	}
	const n = 10_000
	for name, tc := range map[string]projection.Table{
		"a wide row and then many empty rows":                        table(model.MaxTableColumns, n, n, model.StructureAnnotation{}),
		"a long row that covers everything and then many empty rows": table(0, n, n, model.StructureAnnotation{ColSpan: huge, RowSpan: huge}),
		"a wide row that covers the empty rows":                      table(0, n, n, model.StructureAnnotation{RowSpan: huge}),
	} {
		t.Run(name, func(t *testing.T) {
			var b strings.Builder
			rows := otslRows{width: tc.Columns}
			for _, row := range tc.Rows {
				rows.write(row.Cells, &b, func(b *strings.Builder, _ projection.TableCell) { b.WriteString("x") })
			}
			assert.Equal(t, n, strings.Count(b.String(), "x")-strings.Count(b.String(), "<xcel/>"), "every cell is written")
			assert.LessOrEqual(t, rows.steps, 100*2*n)
		})
	}
}
