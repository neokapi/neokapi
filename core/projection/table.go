package projection

import "github.com/neokapi/neokapi/core/model"

// TableCell is one cell of an assembled table. A serializer reads the blocks to
// pick source vs target runs by its own locale, so AssembleTable stays
// locale-agnostic.
type TableCell struct {
	// Content is what stands in the cell, in order. A blank cell has none: the
	// document has a cell there with no text, or none at all, and a serializer
	// writes an empty one so that the cells after it stay under their headings.
	Content []CellContent
	// Header marks a cell that heads its column or row.
	Header bool
	// Column counts from 0. A cell that reaches in from a row above has its place
	// there and leaves a gap in the numbers here.
	Column int
	// ColSpan and RowSpan are how many columns and rows the cell covers, 1 for
	// one that is not merged.
	ColSpan, RowSpan int
}

// CellContent is one thing in a cell: a block, or a table inside it.
type CellContent struct {
	Block *model.Block
	Table *Table
}

// Blocks are the blocks of the cell in order, those of a table inside it
// included, for a serializer whose cells hold no tables.
func (c TableCell) Blocks() []*model.Block { return c.appendTo(nil) }

func (c TableCell) appendTo(blocks []*model.Block) []*model.Block {
	for _, part := range c.Content {
		if part.Block != nil {
			blocks = append(blocks, part.Block)
			continue
		}
		blocks = append(blocks, part.Table.Lead...)
		for _, row := range part.Table.Rows {
			for _, cell := range row.Cells {
				blocks = cell.appendTo(blocks)
			}
		}
	}
	return blocks
}

// TableRow is one assembled row: its cells plus whether the row is a header row.
type TableRow struct {
	Header bool
	Cells  []TableCell
}

// Table is a fully assembled table: its rows of cells plus any Lead blocks —
// direct children of the table group that are not inside a row (a <caption>, an
// index title), in stream order. A serializer renders the Lead blocks (where its
// format has a place for them) and then the rows.
type Table struct {
	Lead []*model.Block
	Rows []TableRow
	// Columns is how many columns every row has.
	Columns int
}

// mostNested is how many tables can stand inside one another. Below that, the
// texts of a table are texts of the cell it stands in.
const mostNested = 20

// AssembleTable groups a table's Part stream into rows of cells — the shared
// generative table-assembly primitive (the table counterpart of WalkInline). It
// consumes parts starting at a table GroupStart (parts[start]) and returns the
// assembled table plus the index of the matching table GroupEnd. Cells are
// gathered per table-row group and laid out by the places their blocks record,
// with a blank wherever the row has none (layOut); a cell's header flag comes
// from its RoleTableHeader role or its row group's "header" property; direct
// table-child blocks outside any row (captions) collect into Lead. Serializers
// render their own markup (GFM, <table>, |===) from one assembly instead of each
// re-deriving rows from the event stream.
func AssembleTable(parts []*model.Part, start int) (end int, table Table) {
	return assembleTable(parts, start, 1)
}

func assembleTable(parts []*model.Part, start, nesting int) (end int, table Table) {
	g, _ := parts[start].Resource.(*model.GroupStart)
	var rows []TableRow
	var slots [][]slot
	var contents [][]CellContent
	add := func(c CellContent, s slot) {
		n := len(rows) - 1
		contents[n] = append(contents[n], c)
		slots[n] = append(slots[n], s)
	}

	end = len(parts) - 1
	depth := 0
	inRow := false
	// flat counts the open groups of a table nested too deep to be one, and flatIn
	// is the cell its texts go to.
	flat, flatIn := 0, slot{}
walk:
	for j := start; j < len(parts); j++ {
		p := parts[j]
		if p == nil {
			continue
		}
		switch p.Type {
		case model.PartGroupStart:
			inner, _ := p.Resource.(*model.GroupStart)
			if flat > 0 {
				flat++
				continue
			}
			if inRow && inner != nil && (inner.Type == model.RoleTable || inner.Type == model.RoleIndex) {
				if nesting == mostNested {
					flat, flatIn = 1, slot{column: inner.NestedColumn()}
					continue
				}
				last, nested := assembleTable(parts, j, nesting+1)
				add(CellContent{Table: &nested}, slot{column: inner.NestedColumn()})
				j = last
				continue
			}
			depth++
			if depth >= 2 && inner != nil && inner.Type == RoleTableRow {
				rows = append(rows, TableRow{Header: inner.Properties["header"] == "true"})
				slots, contents = append(slots, nil), append(contents, nil)
				inRow = true
			}
		case model.PartGroupEnd:
			if flat > 0 {
				flat--
				continue
			}
			depth--
			if depth == 0 {
				end = j
				break walk
			}
			if depth == 1 {
				inRow = false
			}
		case model.PartBlock:
			b, ok := p.Resource.(*model.Block)
			if !ok {
				continue
			}
			if !inRow {
				// A direct table-child block outside any row (a caption).
				if depth == 1 {
					table.Lead = append(table.Lead, b)
				}
				continue
			}
			// Drop a cell that only continues a vertical merge from above — the
			// originating cell's RowSpan already covers this position.
			if b.Properties[model.PropTableVMerge] == "continue" || IsMetadata(b) {
				continue
			}
			if flat > 0 {
				add(CellContent{Block: b}, flatIn)
				continue
			}
			add(CellContent{Block: b}, slotOf(b))
		}
	}

	var laid [][]place
	table.Columns, laid = layOut(g.TableColumns(), slots)
	for r, places := range laid {
		row := rows[r]
		for _, at := range places {
			cell := TableCell{Column: at.column, ColSpan: at.colSpan, RowSpan: at.rowSpan}
			for _, i := range at.slots {
				c := contents[r][i]
				cell.Content = append(cell.Content, c)
				cell.Header = cell.Header || c.Block != nil && c.Block.SemanticRole() == model.RoleTableHeader
			}
			row.Header = row.Header || cell.Header
			row.Cells = append(row.Cells, cell)
		}
		table.Rows = append(table.Rows, row)
	}
	return end, table
}
