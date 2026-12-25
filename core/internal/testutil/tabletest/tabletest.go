// Package tabletest draws the tables of a read document as text, so that a
// format's test can state a table the way a person sees it.
package tabletest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
)

// Table is a drawn table, one string to a row. Its cells are parted by " | ". An
// empty cell is "-", a cell that covers more than itself ends with its columns
// and rows, as in "Name<2x1>", and two texts in one cell are joined by " / ".
type Table []string

// Draw is every table of parts, in the order of the document, and one inside a
// cell right after the table around it. The tables are drawn twice: from the
// groups, as a conversion and the opened file have them, and from what the
// blocks say alone, as a server has them. The two must agree, unless a table
// stands in another one.
func Draw(t *testing.T, parts []*model.Part) []Table {
	t.Helper()
	tables, nested := fromGroups(parts)
	if !nested {
		var blocks []*model.Block
		for _, p := range parts {
			if b, ok := p.Resource.(*model.Block); ok && p.Type == model.PartBlock && !projection.IsMetadata(b) {
				blocks = append(blocks, b)
			}
		}
		assert.Equal(t, tables, FromBlocks(t, blocks), "the blocks alone say the same as the groups")
	}
	return tables
}

// FromGroups draws the tables from the groups alone.
func FromGroups(parts []*model.Part) []Table {
	tables, _ := fromGroups(parts)
	return tables
}

func fromGroups(parts []*model.Part) (tables []Table, nested bool) {
	projection.ProjectStream(parts).Walk(func(n *projection.RenderNode) bool {
		if n.Role == model.RoleTable {
			tables = append(tables, drawNode(n, &nested))
		}
		return true
	})
	return tables, nested
}

func drawNode(table *projection.RenderNode, nested *bool) Table {
	out := Table{}
	for _, row := range table.Children {
		if row.Role != projection.RoleTableRow {
			continue // a caption
		}
		var cells []string
		for _, c := range row.Children {
			var texts []string
			if c.IsLeaf() && len(c.Runs) > 0 {
				texts = append(texts, c.Text())
			}
			for _, child := range c.Children {
				if child.Role == model.RoleTable {
					*nested = true
					texts = append(texts, "[table]")
					continue
				}
				texts = append(texts, child.Text())
			}
			cells = append(cells, drawCell(texts, c.ColSpan, c.RowSpan))
		}
		out = append(out, strings.Join(cells, " | "))
	}
	return out
}

func drawCell(texts []string, columns, rows int) string {
	s := strings.Join(texts, " / ")
	if s == "" {
		s = "-"
	}
	if columns > 1 || rows > 1 {
		s += fmt.Sprintf("<%dx%d>", max(columns, 1), max(rows, 1))
	}
	return s
}

// FromBlocks draws the tables from the places and sizes on blocks.
func FromBlocks(t *testing.T, blocks []*model.Block) []Table {
	t.Helper()
	type cell struct {
		texts         []string
		columns, rows int
	}
	type table struct {
		cells         map[[2]int]*cell
		columns, rows int
	}
	var tables []*table
	byName := map[string]*table{}
	empty := func(sizes []model.TableSize) {
		for _, s := range sizes {
			tables = append(tables, &table{columns: s.Columns, rows: s.Rows})
		}
	}
	for _, b := range blocks {
		s, ok := b.Structure()
		if !ok || s == nil {
			continue
		}
		empty(s.TablesBefore)
		if at := s.Cell; at != nil {
			if byName[at.Table] == nil {
				assert.Equal(t, at.Table, b.Name, "a table is named after its first block")
				byName[at.Table] = &table{cells: map[[2]int]*cell{}, columns: at.Columns}
				tables = append(tables, byName[at.Table])
			}
			in := byName[at.Table]
			assert.Equal(t, in.columns, at.Columns, "every cell says the same width")
			c := in.cells[[2]int{at.Row, at.Column}]
			if c == nil {
				c = &cell{columns: max(s.ColSpan, 1), rows: max(s.RowSpan, 1)}
				in.cells[[2]int{at.Row, at.Column}] = c
			}
			c.texts = append(c.texts, b.SourceText())
			in.rows = max(in.rows, at.Rows, at.Row)
		}
		empty(s.TablesAfter)
	}
	out := make([]Table, 0, len(tables))
	for _, in := range tables {
		require.Positive(t, in.columns, "the table states its width")
		covered := make([][]bool, in.rows+1)
		for i := range covered {
			covered[i] = make([]bool, in.columns+1)
		}
		drawn := Table{}
		for r := 1; r <= in.rows; r++ {
			var cells []string
			for c := 1; c <= in.columns; c++ {
				if covered[r][c] {
					continue
				}
				at := in.cells[[2]int{r, c}]
				if at == nil {
					cells = append(cells, "-")
					continue
				}
				// A file can claim any span. None reaches past the table.
				at.rows, at.columns = min(at.rows, in.rows-r+1), min(at.columns, in.columns-c+1)
				for i := r; i < r+at.rows; i++ {
					for j := c; j < c+at.columns; j++ {
						covered[i][j] = true
					}
				}
				cells = append(cells, drawCell(at.texts, at.columns, at.rows))
			}
			drawn = append(drawn, strings.Join(cells, " | "))
		}
		out = append(out, drawn)
	}
	return slices.Clip(out)
}

// Plain is tables with no merged cells, which every format that has tables can
// write. An empty string is an empty cell.
var Plain = []struct {
	Name string
	Rows [][]string
}{
	{"labels on the left and empty fields on the right", [][]string{{"Name", ""}, {"Address", ""}, {"Phone", ""}, {"Email", ""}, {"Date", ""}, {"Place", ""}, {"Signature", ""}}},
	{"one empty cell", [][]string{{""}}},
	{"rows that hold only their first cell", [][]string{{"Item", "Size", "Price", "Count", "Sum"}, {"Pump", "", "", "", ""}, {"Hose", "", "", "", ""}}},
	{"a heading row that starts with an empty cell", [][]string{{"", "Name", "Phone", "Email"}, {"Buyer", "Ada", "555", ""}, {"Seller", "", "556", ""}}},
	{"an empty row in the middle", [][]string{{"First", "Second"}, {"", ""}, {"", "Last"}}},
	{"empty rows above and below", [][]string{{"", ""}, {"Only", ""}, {"", ""}, {"", ""}}},
	{"no text in any cell", [][]string{{"", ""}, {"", ""}}},
}

// Drawn is how Draw shows rows.
func Drawn(rows [][]string) Table {
	out := Table{}
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, text := range row {
			cells[i] = drawCell([]string{text}, 1, 1)
		}
		out = append(out, strings.Join(cells, " | "))
	}
	return out
}
