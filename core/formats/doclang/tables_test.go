package doclang_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	doclangfmt "github.com/neokapi/neokapi/core/formats/doclang"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/internal/testutil/tabletest"
	"github.com/neokapi/neokapi/core/model"
)

func readTables(t *testing.T, doc string) []*model.Part {
	t.Helper()
	r := doclangfmt.NewReader()
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(doc, model.LocaleEnglish)))
	defer r.Close()
	return testutil.CollectParts(t, r.Read(t.Context()))
}

func otslRow(cells ...string) string {
	var b strings.Builder
	for _, text := range cells {
		switch {
		case text == "":
			b.WriteString("<ecel/>")
		case strings.HasPrefix(text, "<"):
			b.WriteString(text)
		default:
			b.WriteString("<fcel/>" + text)
		}
	}
	return b.String() + "<nl/>"
}

func TestTable_KeepsItsEmptyCells(t *testing.T) {
	for _, tc := range tabletest.Plain {
		t.Run(tc.Name, func(t *testing.T) {
			var body strings.Builder
			for _, row := range tc.Rows {
				body.WriteString(otslRow(row...))
			}
			parts := readTables(t, doclangDoc("<text>Before.</text><table>"+body.String()+"</table><text>After.</text>"))
			want := []tabletest.Table{tabletest.Drawn(tc.Rows)}
			assert.Equal(t, want, tabletest.Draw(t, parts))
			assert.Equal(t, want, tabletest.Draw(t, readTables(t, string(renderParts(t, parts)))), "written and read again")
		})
	}
}

func TestTable_MergedCells(t *testing.T) {
	for name, tc := range map[string]struct {
		rows []string
		want tabletest.Table
	}{
		"over two columns": {
			[]string{otslRow("Contact", "Details", "<lcel/>"), otslRow("A", "", ""), otslRow("", "", "C")},
			tabletest.Table{"Contact | Details<2x1>", "A | - | -", "- | - | C"},
		},
		"over three rows": {
			[]string{otslRow("Group", "One", ""), otslRow("<ucel/>", "", ""), otslRow("<ucel/>", "", "Two")},
			tabletest.Table{"Group<1x3> | One | -", "- | -", "- | Two"},
		},
		"over rows and columns under an empty cell": {
			[]string{otslRow("", "", "Head"), otslRow("Both", "<lcel/>", ""), otslRow("<ucel/>", "<xcel/>", "")},
			tabletest.Table{"- | - | Head", "Both<2x2> | -", "-"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			parts := readTables(t, doclangDoc("<table>"+strings.Join(tc.rows, "")+"</table>"))
			assert.Equal(t, []tabletest.Table{tc.want}, tabletest.Draw(t, parts))
			out := string(renderParts(t, parts))
			assert.Contains(t, strings.Join(strings.Fields(out), ""), strings.Join(tc.rows, ""), "every token goes back")
		})
	}
}

// tableOf is the parts of a table as a reader that places its cells sends them.
func tableOf(columns int, rows ...[]*model.Part) []*model.Part {
	table := gStart("t", "table")
	table.Resource.(*model.GroupStart).Properties = map[string]string{model.PropTableColumns: strconv.Itoa(columns)}
	parts := []*model.Part{dlLayerStart(), table}
	for i, row := range rows {
		id := fmt.Sprintf("r%d", i)
		parts = append(append(append(parts, gStart(id, "table-row")), row...), gEnd(id))
	}
	return append(parts, gEnd("t"), dlLayerEnd())
}

func cellAt(grid *model.Grid, row, column int, text string, mark ...func(*model.StructureAnnotation)) *model.Part {
	b := model.NewBlock(fmt.Sprintf("b%d.%d.%s", row, column, text), text)
	b.SetSemanticRole(model.RoleTableCell, 0)
	grid.Place(b, row, column)
	s, _ := b.Structure()
	for _, m := range mark {
		m(s)
	}
	return &model.Part{Type: model.PartBlock, Resource: b}
}

func TestTable_WritesATableFromAnotherFormat(t *testing.T) {
	line := func(parts []*model.Part) string {
		out := string(renderParts(t, parts))
		out = out[strings.Index(out, "<table>")+len("<table>") : strings.Index(out, "</table>")]
		return strings.Join(strings.Fields(out), " ")
	}

	grid := model.NewGrid(3)
	assert.Equal(t, "<ecel/><fcel/>One Two<ecel/><nl/> <ecel/><ecel/><ecel/><nl/> <fcel/>A<ecel/><fcel/>C<nl/>",
		line(tableOf(3,
			[]*model.Part{cellAt(&grid, 1, 2, "One"), cellAt(&grid, 1, 2, "Two")},
			nil,
			[]*model.Part{cellAt(&grid, 3, 1, "A"), cellAt(&grid, 3, 3, "C")},
		)), "two texts in one cell, a row with no text, and a gap")

	outer, inner := model.NewGrid(2), model.NewGrid(2)
	nested := gStart("n", "table")
	nested.Resource.(*model.GroupStart).Properties = map[string]string{model.PropNestedColumn: "1"}
	assert.Equal(t, "<fcel/>Above Inner Below<fcel/>Beside<nl/>",
		line(tableOf(2, []*model.Part{
			cellAt(&outer, 1, 1, "Above"),
			nested, gStart("nr", "table-row"), cellAt(&inner, 1, 2, "Inner"), gEnd("nr"), gEnd("n"),
			cellAt(&outer, 1, 1, "Below"), cellAt(&outer, 1, 2, "Beside"),
		})), "the text of a table in a cell")
}

// A document can claim any width and any span.
func TestTable_WritesNoMoreThanItsCells(t *testing.T) {
	const most = model.MaxTableColumns
	wide := func(s *model.StructureAnnotation) { s.ColSpan, s.RowSpan = most, 1<<30 }
	grid := model.NewGrid(most)
	rows := make([][]*model.Part, 2000)
	for i := range rows {
		rows[i] = []*model.Part{cellAt(&grid, i+1, 1, "A", wide), cellAt(&grid, i+1, 2, "B", wide)}
	}
	out := renderParts(t, tableOf(most, rows...))
	assert.Less(t, len(out), 4<<20)
	assert.Equal(t, 2000, strings.Count(string(out), "<fcel/>B"))
}
