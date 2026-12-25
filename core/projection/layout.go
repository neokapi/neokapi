package projection

import (
	"cmp"
	"slices"

	"github.com/neokapi/neokapi/core/model"
)

// slot is one thing that stands in a row of a table: a block, or a table or list
// inside a cell. column counts from 1 and is 0 where nobody recorded it. The
// spans are what the document claims.
type slot struct{ column, colSpan, rowSpan int }

// place is one cell of a table as it is laid out.
type place struct {
	// slots are the indexes, in the row, of what is in the cell. A blank cell has
	// none.
	slots []int
	// column counts from 0, over the columns of the layout.
	column, colSpan, rowSpan int
	// fill is the colour of a blank cell.
	fill model.Color
}

// MostColumns is the widest table a position is believed for, unless a row holds
// more cells than that. It is the most columns a cell can cover in HTML.
const MostColumns = 1000

// mostGaps is how many columns the cells of a table can skip or cover side by
// side, all of them together. A format that writes each column on its own writes
// that many.
const mostGaps = 50_000_000

// layOut says what stands in every row of a table from left to right, with a
// blank wherever no cell stands and none above or beside reaches in. columns is
// how many the table states, 0 for one that states none; the result is never
// narrower. Slots of a row with the same column are in one cell, and a slot with
// no column stands after the one before it.
//
// The numbers come from a document, which can claim anything, so the size of the
// result follows the slots and the rows that exist. A cell reaches no further
// than the next cell, so a false span never hides one, and into no more rows once
// the table has far more covered places than cells. Cells scattered over a large
// grid leave far more blanks than there are cells: the layout then keeps only the
// columns where a cell starts or ends, and draws blanks beside one another as one.
//
// fills are the colours of empty cells, in any order.
//
// tableGrid in packages/ui (FormatPreview.tsx) does the same for the cells of a
// passage. Both are tested on testdata/table-layout.json.
func layOut(columns int, rows [][]slot, fills ...model.BlankFill) (width int, out [][]place) {
	var l layout
	return l.run(columns, rows, fills)
}

// layout is the state of layOut.
type layout struct {
	// most is the last column a position is believed for, and wide the last one a
	// cell with no column is put in while a row has room.
	most, wide int
	// gaps is how many more columns cells can skip or cover side by side.
	gaps int
	// steps counts the work, for the tests.
	steps int
}

func (l *layout) run(columns int, rows [][]slot, fills []model.BlankFill) (width int, out [][]place) {
	most, count := MostColumns, 0
	for _, row := range rows {
		most = max(most, len(row))
		count += len(row)
	}
	if columns < 0 || columns > most {
		columns = 0
	}
	l.most, l.gaps = most, min(2*MostColumns*count, 20*count+mostGaps)
	// budget is how many blanks a table may have beside its cells, and how many
	// places of the rows below its merged cells may cover.
	budget := 20*count + 1000
	if l.wide = most; columns > 0 {
		l.wide = columns
	}

	own := make([][]*laidCell, len(rows))
	var above []*laidCell
	reach := columns
	covered := 0 // how often a cell of a row above reached into the next, at least
	for r, row := range rows {
		own[r] = l.cellsOf(row, above, r, len(rows))
		above = l.across(above, own[r], r)
		if covered += len(above) - len(own[r]); covered > budget {
			above = nil
		}
		for _, c := range own[r] {
			width = max(width, c.column)
			reach = max(reach, c.end-1)
		}
	}
	// A table that states its columns ends there. Every other one ends where its
	// last cell does, and no table before the column its last cell starts in.
	if width = max(width, columns); columns == 0 {
		width = max(width, min(reach, most))
	}

	filled := make(map[int][]model.BlankFill, len(rows))
	for _, f := range model.CheckedBlanks(fills) {
		if f.Row <= len(rows) && f.Column <= width {
			filled[f.Row-1] = append(filled[f.Row-1], f)
		}
	}

	// index is the place in the row of every column drawn, by where the column
	// starts, and of the end of the last one. starts is the other way around.
	last := width + 1
	sparse := width*len(rows) > budget
	index := make(map[int]int, width+1)
	starts := []int{1, last}
	if sparse {
		for _, row := range own {
			for _, c := range row {
				c.end = min(c.end, last)
				starts = append(starts, c.column, c.end)
			}
		}
		for _, row := range filled {
			for _, f := range row {
				starts = append(starts, f.Column, min(f.End(), last))
			}
		}
		slices.Sort(starts)
		starts = slices.Compact(starts)
		for i, e := range starts {
			index[e] = i
		}
		width = len(starts) - 1
	} else {
		for i := range width + 1 {
			index[i+1] = i
		}
	}

	out = make([][]place, len(rows))
	above, covered = nil, 0
	for r := range rows {
		colors := filled[r]
		slices.SortStableFunc(colors, func(a, b model.BlankFill) int { return cmp.Compare(a.Column, b.Column) })
		blanks := func(from, to int) {
			for i := from; i < to; {
				l.steps++
				at := i + 1
				if sparse {
					at = starts[i]
				}
				for len(colors) > 0 && colors[0].End() <= at {
					l.steps++
					colors = colors[1:]
				}
				p := place{column: i, colSpan: 1, rowSpan: 1}
				end := to // the first column with another colour
				if len(colors) > 0 {
					if f := colors[0]; f.Column <= at {
						p.fill, end = f.Background, index[min(f.End(), last)]
					} else {
						end = index[min(f.Column, last)]
					}
				}
				if sparse {
					p.colSpan = min(max(end, i+1), to) - i
				}
				out[r] = append(out[r], p)
				i += p.colSpan
			}
		}
		above = l.across(above, own[r], r)
		drawnTo := 0
		for _, c := range above {
			start := index[c.column]
			blanks(drawnTo, start)
			drawnTo = min(index[min(c.end, last)], width)
			if c.drawn {
				covered += max(min(c.end, last)-c.column, 1)
				out[c.row][c.index].rowSpan++
				continue
			}
			c.row, c.index, c.drawn = r, len(out[r]), true
			out[r] = append(out[r], place{slots: c.slots, column: start, colSpan: drawnTo - start, rowSpan: 1})
		}
		blanks(drawnTo, width)
		if covered > budget {
			above = nil
		}
	}
	return width, out
}

// laidCell is a cell while its table is laid out.
type laidCell struct {
	slots []int
	// column is the first column, and end and until the first column and row the
	// cell does not reach.
	column, end, until int
	// row and index are where a drawn cell is in the result.
	row, index int
	drawn      bool
}

// cellsOf puts the slots of row r into cells, from left to right. above are the
// cells of the rows before it that may reach in. A slot with no column takes the
// first one that is free up to wide, and where none is, the one after the cell
// before it: a cell that says it covers more ends there.
func (l *layout) cellsOf(row []slot, above []*laidCell, r, rows int) []*laidCell {
	cells := make([]*laidCell, 0, len(row))
	at := make(map[int]*laidCell, len(row))
	next, after := 1, 1
	for i, s := range row {
		column := s.column
		if column < 1 || column > l.most || !l.take(column-after) {
			if column = l.freeColumn(above, next, r); column > max(l.wide, len(row)) || !l.take(column-after) {
				column = after
			}
		}
		if c := at[column]; c != nil {
			c.slots = append(c.slots, i)
			continue
		}
		c := &laidCell{
			slots: []int{i}, column: column, end: column + 1,
			until: r + min(max(s.rowSpan, 1), rows-r),
		}
		if more := min(s.colSpan, l.most) - 1; more > 0 && l.take(more) {
			c.end += more
		}
		cells = append(cells, c)
		at[column] = c
		next, after = c.end, column+1
	}
	slices.SortFunc(cells, func(a, b *laidCell) int { return cmp.Compare(a.column, b.column) })
	for i := 1; i < len(cells); i++ {
		cells[i-1].end = min(cells[i-1].end, cells[i].column)
	}
	return cells
}

// take takes n columns from the ones cells can skip or cover side by side, and
// reports whether there were as many.
func (l *layout) take(n int) bool {
	if n > l.gaps {
		return false
	}
	l.gaps -= max(n, 0)
	return true
}

// freeColumn is the first column from column on that no cell of above covers in
// row r.
func (l *layout) freeColumn(above []*laidCell, column, r int) int {
	for i := max(0, firstFrom(above, column+1)-1); i < len(above) && above[i].column <= column; i++ {
		l.steps++
		if above[i].until > r {
			column = max(column, above[i].end)
		}
	}
	return column
}

// firstFrom is the index of the first of cells that starts at column or after.
func firstFrom(cells []*laidCell, column int) int {
	i, _ := slices.BinarySearchFunc(cells, column, func(c *laidCell, column int) int { return cmp.Compare(c.column, column) })
	return i
}

// across is what stands in row r from left to right: its own cells, and those of
// the rows above that reach in. One from above ends at the first row with a cell
// in its way.
func (l *layout) across(above, own []*laidCell, r int) []*laidCell {
	l.steps += len(above) + len(own)
	cells := make([]*laidCell, 0, len(above)+len(own))
	for _, c := range above {
		k := firstFrom(own, c.column)
		if c.until > r && (k == len(own) || own[k].column >= c.end) {
			cells = append(cells, c)
		}
	}
	cells = append(cells, own...)
	slices.SortFunc(cells, func(a, b *laidCell) int { return cmp.Compare(a.column, b.column) })
	for i := 1; i < len(cells); i++ {
		if !cells[i-1].drawn {
			cells[i-1].end = min(cells[i-1].end, cells[i].column)
		}
	}
	return cells
}

// slotOf is the slot of a block.
func slotOf(b *model.Block) slot {
	at := b.TablePlace()
	return slot{column: at.Column, colSpan: at.Columns, rowSpan: at.Rows}
}

// RowEnds says where the rows of a table end, for a format that writes every
// column on its own and takes a row that is short. A document can claim any
// width, so once a table has far more empty cells than cells, a row ends with
// its last cell.
type RowEnds struct{ cells, blanks int }

// End takes the next row, whose columns count from 0: how many cells it has, the
// column after the last one, and how many columns the table has. It returns the
// column after the last one to write.
func (e *RowEnds) End(cells, last, width int) int {
	e.cells += cells
	if e.blanks += width - last; e.blanks > 20*e.cells+1000 {
		return last
	}
	return width
}
