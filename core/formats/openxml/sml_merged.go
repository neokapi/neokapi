package openxml

import (
	"cmp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// mergedRange is a merged range of a worksheet (<mergeCell>, ECMA-376-1
// §18.3.1.54): the column and row of its first cell, counting from 0, and its
// extent in cells, at least 1 each.
type mergedRange struct{ col, row, cols, rows int32 }

// mergedRanges are the merged ranges of one worksheet in the order of their
// first cells. A workbook keeps those of all its sheets while it is read, so what
// it keeps grows with the ranges it states and not with the cells they claim.
type mergedRanges []mergedRange

// maxMerged limits the merged ranges kept for one workbook. Each counts as one,
// and as one more for every 16 columns it covers of its sheet, which is what a
// mergedSweep spends on it. A range past the limit is left out, and its cells are
// read as cells that are not merged.
const maxMerged = 1 << 20

// add takes the range at ref, such as "A1:B2", and passes over a malformed one.
// width is how many columns a mergedSweep of the sheet has, and merged what the
// ranges of the workbook have come to.
func (m *mergedRanges) add(ref string, width int, merged *int) {
	lo, hi, _ := strings.Cut(ref, ":")
	c0, r0, ok0 := parseCellRefA1(lo)
	c1, r1, ok1 := parseCellRefA1(hi)
	r1 = min(r1, model.MaxTableRows-1)
	if !ok0 || !ok1 || c1 < c0 || r1 < r0 {
		return
	}
	across := c1 - c0 + 1
	cost := 1 + across/16
	if width > 0 {
		cost = 1 + min(across, width)/16
	}
	if *merged > maxMerged-cost {
		return
	}
	*merged += cost
	*m = append(*m, mergedRange{int32(c0), int32(r0), int32(across), int32(r1 - r0 + 1)})
}

func (r mergedRange) compare(o mergedRange) int {
	return cmp.Or(cmp.Compare(r.row, o.row), cmp.Compare(r.col, o.col))
}

// sort puts the ranges in order, and keeps one of those that begin at one cell.
func (m *mergedRanges) sort() {
	slices.SortStableFunc(*m, mergedRange.compare)
	*m = slices.Clip(slices.CompactFunc(*m, func(a, b mergedRange) bool { return a.compare(b) == 0 }))
}

// at is the extent of the range whose first cell is at col and row: one cell for
// a cell that begins none.
func (m mergedRanges) at(col, row int) (cols, rows int, merged bool) {
	if i, ok := m.find(col, row); ok {
		return int(m[i].cols), int(m[i].rows), true
	}
	return 1, 1, false
}

func (m mergedRanges) find(col, row int) (int, bool) {
	if len(m) == 0 || row >= model.MaxTableRows {
		return 0, false
	}
	return slices.BinarySearchFunc(m, mergedRange{col: int32(col), row: int32(row)}, mergedRange.compare)
}

// mergedSweep tells which cells of a worksheet a merged range covers, asked in
// the order of the file, which goes down the sheet row by row. A range shows its
// first cell. A file can hold values in the others, and the sheet does not show
// them.
type mergedSweep struct {
	ranges mergedRanges
	// begun is how many of the ranges begin at row or above it.
	begun, row int
	// until is, by column, the row after the last one that a range begun covers.
	until []int32
}

// sweep begins a pass over the cells of a sheet, in its first width columns.
func (m mergedRanges) sweep(width int) *mergedSweep {
	w := &mergedSweep{ranges: m}
	if len(m) > 0 {
		w.until = make([]int32, width)
	}
	return w
}

// covers reports whether the cell at ref is under a merged range. It is false
// for a cell above the one asked about before, which no spreadsheet writes.
func (w *mergedSweep) covers(ref string) bool {
	if len(w.until) == 0 {
		return false
	}
	col, row, ok := parseCellRefA1(ref)
	if !ok || col >= len(w.until) || row >= model.MaxTableRows || row < w.row {
		return false
	}
	w.row = row
	for ; w.begun < len(w.ranges) && int(w.ranges[w.begun].row) <= row; w.begun++ {
		r := w.ranges[w.begun]
		for c := int(r.col); c < min(int(r.col+r.cols), len(w.until)); c++ {
			w.until[c] = max(w.until[c], r.row+r.rows)
		}
	}
	if row >= int(w.until[col]) {
		return false
	}
	_, first := w.ranges.find(col, row)
	return !first
}
