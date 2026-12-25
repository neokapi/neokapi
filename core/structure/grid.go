package structure

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"

	"github.com/neokapi/neokapi/core/model"
)

type gridCell struct {
	b              *model.Block
	col, row, page int
	// cols and rows are how many the cell covers (limitSpans).
	cols, rows int
}

func gridCellOf(b *model.Block) (gridCell, bool) {
	g, ok := b.Geometry()
	if !ok || g == nil || g.Origin != model.OriginCellGrid {
		return gridCell{}, false
	}
	col, okCol := whole(g.BBox.X)
	row, okRow := whole(g.BBox.Y)
	if !okCol || !okRow {
		return gridCell{}, false
	}
	return gridCell{b: b, col: col, row: row, page: g.Page, cols: 1, rows: 1}, true
}

func blockResource(p *model.Part) *model.Block {
	if p == nil || p.Type != model.PartBlock {
		return nil
	}
	b, _ := p.Resource.(*model.Block)
	return b
}

// SpreadsheetGridToTables rewrites a materialized part stream so flat spreadsheet
// cells become canonical table groups (GroupStart "table"/"table-row" plus
// RoleTableCell / RoleTableHeader), letting a structural writer (markdown, html,
// asciidoc, doclang) render a real table on cross-format export instead of a
// flat list of cell values.
//
// Cells are recognized purely by their cell-grid geometry (Origin "cell-grid";
// BBox X/Y = col/row), so the transform is format-agnostic — any reader that
// stamps that geometry benefits. Cells are grouped into one table per geometry
// Page (worksheet), the first row is marked as the header, and every cell gets a
// "column" property so column-aware writers align sparse rows while sequential
// writers still see a filled rectangle.
//
// A cell that references a deduplicated shared block via the "siIndex" property
// is the canonical position+text for that string; the now-redundant standalone
// shared block (same siIndex, no cell geometry) is dropped so it is not also
// rendered as a loose paragraph. Streams without any cell-grid blocks are
// returned unchanged, so non-spreadsheet exports are unaffected.
func SpreadsheetGridToTables(parts []*model.Part, groupCounter *int) []*model.Part {
	// Pass 1: which shared-string indices are represented by a grid cell, so the
	// deduplicated source blocks they came from can be dropped.
	claimed := map[string]bool{}
	hasGrid := false
	for _, p := range parts {
		b := blockResource(p)
		if b == nil {
			continue
		}
		if _, ok := gridCellOf(b); ok {
			hasGrid = true
			if si := b.Properties["siIndex"]; si != "" {
				claimed[si] = true
			}
		}
	}
	if !hasGrid {
		return parts
	}

	// Pass 2: replace each contiguous run of grid cells (a worksheet's cells sit
	// between its layer markers) with table groups; drop the now-redundant
	// shared-string source blocks; pass everything else through in order.
	out := make([]*model.Part, 0, len(parts))
	dropBracket := tableBracketFilter()
	var run []*model.Block
	flush := func() {
		if len(run) == 0 {
			return
		}
		out = append(out, gridTableParts(run, groupCounter)...)
		run = nil
	}
	for _, p := range parts {
		b := blockResource(p)
		switch {
		case b != nil && isGridCell(b):
			run = append(run, b)
		case b != nil && isRedundantForGrid(b, claimed):
			// Represented in the grid already — drop.
		case dropBracket(p):
			// Already bracketed by the reader; this pass rebuilds it.
		default:
			flush()
			out = append(out, p)
		}
	}
	flush()
	return out
}

func isGridCell(b *model.Block) bool {
	_, ok := gridCellOf(b)
	return ok
}

// tableBracketFilter drops the table and table-row groups a reader already
// emitted around its cells, matching each end to the start that opened it so no
// other group is disturbed.
//
// A reader brackets its rows so a streaming writer can render the grid a row at
// a time. This pass rebuilds the same structure from geometry, and does more
// with it — splitting disjoint regions, carrying merge spans — so where both
// run, this one owns the result and the incoming brackets go.
func tableBracketFilter() func(*model.Part) bool {
	open := map[string]bool{}
	return func(p *model.Part) bool {
		switch p.Type {
		case model.PartGroupStart:
			g, ok := p.Resource.(*model.GroupStart)
			if !ok || (g.Type != "table" && g.Type != "table-row") {
				return false
			}
			open[g.ID] = true
			return true
		case model.PartGroupEnd:
			g, ok := p.Resource.(*model.GroupEnd)
			if !ok || !open[g.ID] {
				return false
			}
			delete(open, g.ID)
			return true
		}
		return false
	}
}

// isRedundantForGrid reports whether a non-grid block merely duplicates content
// the grid already carries, so it should not also render as a loose paragraph:
//   - a deduplicated shared-string source block whose index a grid cell claims;
//   - an Excel table-column name block, which exists only to keep the worksheet
//     valid on round-trip and repeats the header row's text.
func isRedundantForGrid(b *model.Block, claimed map[string]bool) bool {
	if isGridCell(b) {
		return false
	}
	if b.Type == "table-column" {
		return true
	}
	si := b.Properties["siIndex"]
	return si != "" && claimed[si]
}

// gridTableParts emits one table per geometry Page, in first-seen page order.
func gridTableParts(cells []*model.Block, groupCounter *int) []*model.Part {
	var pageOrder []int
	byPage := map[int][]gridCell{}
	for _, b := range cells {
		gc, ok := gridCellOf(b)
		if !ok {
			continue
		}
		if _, seen := byPage[gc.page]; !seen {
			pageOrder = append(pageOrder, gc.page)
		}
		byPage[gc.page] = append(byPage[gc.page], gc)
	}

	var parts []*model.Part
	for _, page := range pageOrder {
		limitSpans(byPage[page])
		for _, region := range splitRegions(byPage[page]) {
			parts = append(parts, regionParts(region, groupCounter)...)
		}
	}
	return parts
}

// limitSpans gives every cell of a sheet the extent it covers. A file can claim
// that a merged cell covers the whole sheet, and each covered place is looked at
// here, so once the cells ask for far more of them than there are cells, a cell
// covers itself alone.
func limitSpans(cells []gridCell) {
	budget := 20*len(cells) + 1000
	for i := range cells {
		c := &cells[i]
		g, _ := c.b.Geometry()
		columns, _ := whole(g.BBox.W)
		rows, _ := whole(g.BBox.H)
		at := model.LimitPlace(c.row+1, c.col+1, columns, rows)
		if n := at.Columns * at.Rows; n > 1 && n <= budget {
			budget -= n
			c.cols, c.rows = at.Columns, at.Rows
		}
	}
}

// whole is a number of the cell grid, and whether a sheet can have it.
func whole(f float64) (int, bool) {
	if f >= 0 && f <= model.MaxTableRows {
		return int(f), true
	}
	return 0, false
}

// splitRegions partitions a worksheet's cells into disjoint table regions:
// connected components over occupied grid positions (4-neighbour adjacency,
// accounting for merged-cell coverage). A sheet with a data table and a separate
// criteria block (separated by a blank row/column) yields two regions rather
// than one wide sparse table. Components are returned in reading order (the
// top-left-most origin first).
func splitRegions(cells []gridCell) [][]gridCell {
	origin := map[[2]int]gridCell{}
	covered := map[[2]int]bool{}
	for _, gc := range cells {
		origin[[2]int{gc.row, gc.col}] = gc
		for dr := range gc.rows {
			for dc := range gc.cols {
				covered[[2]int{gc.row + dr, gc.col + dc}] = true
			}
		}
	}

	keys := make([][2]int, 0, len(origin))
	for k := range origin {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})

	comp := map[[2]int]int{}
	next := 0
	neigh := [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}}
	for _, k := range keys {
		if _, ok := comp[k]; ok {
			continue
		}
		id := next
		next++
		queue := [][2]int{k}
		comp[k] = id
		for len(queue) > 0 {
			q := queue[0]
			queue = queue[1:]
			for _, d := range neigh {
				n := [2]int{q[0] + d[0], q[1] + d[1]}
				if covered[n] {
					if _, ok := comp[n]; !ok {
						comp[n] = id
						queue = append(queue, n)
					}
				}
			}
		}
	}

	groups := make([][]gridCell, next)
	for _, k := range keys {
		groups[comp[k]] = append(groups[comp[k]], origin[k])
	}
	return groups
}

// regionParts renders one region. A region of at least two rows and two columns
// becomes a table (its first row the header); anything smaller (a stray label or
// single column) renders as loose blocks so it is not forced into a 1×N table.
func regionParts(region []gridCell, groupCounter *int) []*model.Part {
	origin := map[[2]int]gridCell{}
	covered := map[[2]int]bool{}
	minRow, minCol := math.MaxInt, math.MaxInt
	maxRow, maxCol := 0, 0
	for _, gc := range region {
		origin[[2]int{gc.row, gc.col}] = gc
		if gc.row < minRow {
			minRow = gc.row
		}
		if gc.col < minCol {
			minCol = gc.col
		}
		for dr := range gc.rows {
			for dc := range gc.cols {
				pr, pc := gc.row+dr, gc.col+dc
				covered[[2]int{pr, pc}] = true
				if pr > maxRow {
					maxRow = pr
				}
				if pc > maxCol {
					maxCol = pc
				}
			}
		}
	}

	if maxRow-minRow < 1 || maxCol-minCol < 1 {
		return looseBlocks(region)
	}
	return tableParts(origin, covered, minRow, minCol, maxRow, maxCol, groupCounter)
}

// looseBlocks emits a region's cells as plain blocks in reading order (used for
// degenerate single-row / single-column regions).
func looseBlocks(region []gridCell) []*model.Part {
	sort.Slice(region, func(i, j int) bool {
		if region[i].row != region[j].row {
			return region[i].row < region[j].row
		}
		return region[i].col < region[j].col
	})
	parts := make([]*model.Part, 0, len(region))
	for _, gc := range region {
		parts = append(parts, &model.Part{Type: model.PartBlock, Resource: gc.b})
	}
	return parts
}

// tableParts renders a region's rectangle as a table. Cells carry their place in
// the region, which replaces the one they have in the sheet; merged cells carry
// ColSpan/RowSpan and the positions they cover emit no cell; genuine gaps emit an
// empty placeholder, unless the region is far larger than its cells.
func tableParts(origin map[[2]int]gridCell, covered map[[2]int]bool, minRow, minCol, maxRow, maxCol int, groupCounter *int) []*model.Part {
	*groupCounter++
	tid := fmt.Sprintf("xltbl%d", *groupCounter)
	grid := model.NewGridOf(tid, maxCol-minCol+1)
	parts := []*model.Part{{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: tid, Name: "table", Type: "table", Properties: grid.Properties()}}}

	rows := map[int][]gridCell{}
	gaps := (maxRow-minRow+1)*(maxCol-minCol+1) <= 20*len(origin)+1000
	for row := minRow; gaps && row <= maxRow; row++ {
		for col := minCol; col <= maxCol; col++ {
			// A position that a merged cell covers is that cell's.
			if key := [2]int{row, col}; origin[key].b == nil && !covered[key] {
				id := fmt.Sprintf("%sr%dc%d", tid, row, col)
				rows[row] = append(rows[row], gridCell{b: &model.Block{ID: id}, col: col, cols: 1, rows: 1})
			}
		}
	}
	for at, c := range origin {
		rows[at[0]] = append(rows[at[0]], c)
	}

	for row := minRow; row <= maxRow; row++ {
		rid := fmt.Sprintf("%sr%d", tid, row)
		header := row == minRow
		rowProps := map[string]string{}
		role := model.RoleTableCell
		if header {
			rowProps["header"] = "true"
			role = model.RoleTableHeader
		}
		parts = append(parts, &model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: rid, Name: "table-row", Type: "table-row", Properties: rowProps}})
		slices.SortFunc(rows[row], func(a, b gridCell) int { return cmp.Compare(a.col, b.col) })
		for _, c := range rows[row] {
			c.b.Type = "table-cell"
			c.b.SetSemanticRole(role, 0)
			if c.b.Properties == nil {
				c.b.Properties = map[string]string{}
			}
			c.b.Properties["column"] = strconv.Itoa(c.col - minCol)
			grid.PlaceMerged(c.b, row-minRow+1, c.col-minCol+1, c.cols, c.rows)
			parts = append(parts, &model.Part{Type: model.PartBlock, Resource: c.b})
		}
		parts = append(parts, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: rid}})
	}
	return append(parts, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: tid}})
}
