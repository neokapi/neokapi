package model

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLimitPlace(t *testing.T) {
	for name, tc := range map[string]struct {
		row, column, columns, rows int
		want                       TablePlace
	}{
		"a cell":                         {3, 2, 1, 1, TablePlace{3, 2, 1, 1}},
		"a merged cell":                  {3, 2, 4, 5, TablePlace{3, 2, 4, 5}},
		"no spans":                       {1, 1, 0, 0, TablePlace{1, 1, 1, 1}},
		"negative numbers":               {-1, -2, -3, -4, TablePlace{0, 0, 1, 1}},
		"the largest numbers there are":  {math.MaxInt, math.MaxInt, math.MaxInt, math.MaxInt, TablePlace{0, 0, MaxTableColumns, MaxTableRows}},
		"the smallest":                   {math.MinInt, math.MinInt, math.MinInt, math.MinInt, TablePlace{0, 0, 1, 1}},
		"the last cell of all":           {MaxTableRows, MaxTableColumns, 9, 9, TablePlace{MaxTableRows, MaxTableColumns, 1, 1}},
		"one past the last":              {MaxTableRows + 1, MaxTableColumns + 1, 1, 1, TablePlace{0, 0, 1, 1}},
		"a cell that reaches everywhere": {2, 3, math.MaxInt, math.MaxInt, TablePlace{2, 3, MaxTableColumns - 2, MaxTableRows - 1}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, LimitPlace(tc.row, tc.column, tc.columns, tc.rows))
		})
	}
}

func TestBlockTablePlace(t *testing.T) {
	b := NewBlock("a", "A")
	assert.Equal(t, TablePlace{0, 0, 1, 1}, b.TablePlace())
	for value, column := range map[string]int{"2": 3, "0": 1, "-1": 0, "-9223372036854775808": 0, "16383": 16384, "16384": 0, "9223372036854775807": 0, "x": 0} {
		b.Properties["column"] = value
		assert.Equal(t, TablePlace{0, column, 1, 1}, b.TablePlace(), value)
	}
	b.SetStructure(&StructureAnnotation{ColSpan: 1 << 40, RowSpan: 2, Cell: &CellPosition{Row: 4, Column: 5}})
	assert.Equal(t, TablePlace{4, 5, MaxTableColumns - 4, 2}, b.TablePlace())
}

func TestGroupColumns(t *testing.T) {
	var none *GroupStart
	assert.Zero(t, none.TableColumns())
	for value, want := range map[string]int{"3": 3, "": 0, "-3": 0, "16384": 16384, "16385": 0, "99999999999999999999": 0} {
		g := &GroupStart{Properties: map[string]string{PropTableColumns: value, PropNestedColumn: value}}
		assert.Equal(t, want, g.TableColumns(), value)
		assert.Equal(t, want, g.NestedColumn(), value)
	}
}

func TestMergedCells(t *testing.T) {
	var m MergedCells
	m.Add(TablePlace{Row: 1, Column: 2, Columns: 2, Rows: 3})
	m.Add(TablePlace{Row: 1, Column: 5, Columns: 9, Rows: 2})
	assert.Equal(t, 1, m.Free(2, 1, 6))
	assert.Equal(t, 4, m.Free(2, 2, 6), "past the cell that covers two columns")
	assert.Equal(t, 6, m.Free(2, 5, 6), "no column left")
	assert.Equal(t, 5, m.Free(3, 5, 6), "a cell over two rows does not reach the third")
	assert.Equal(t, 2, m.Free(4, 2, 6))
}

// The work grows with the number of cells, whatever each of them claims to
// cover. It is counted, because a time depends on the machine.
func TestMergedCells_WorkFollowsTheCells(t *testing.T) {
	const columns = MaxTableColumns
	for name, claim := range map[string]struct{ columns, rows int }{
		"every cell covers everything":  {math.MaxInt, math.MaxInt},
		"every cell covers many rows":   {1, 1 << 20},
		"every cell covers half a line": {columns / 2, 9999},
	} {
		t.Run(name, func(t *testing.T) {
			work := func(cells int) int {
				var m MergedCells
				row, column := 1, 1
				for range cells {
					if column = m.Free(row, column, columns+1); column > columns {
						row++
						column = m.Free(row, 1, columns+1)
					}
					at := LimitPlace(row, column, claim.columns, claim.rows)
					m.Add(at)
					column += at.Columns
				}
				return m.steps
			}
			few, many := work(50_000), work(200_000)
			// A refused place counts as well, at most two to a cell.
			assert.LessOrEqual(t, many, 23*200_000+1000)
			assert.LessOrEqual(t, many, 4*few+4000)
		})
	}
}
