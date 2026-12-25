package format

import (
	"context"

	"github.com/neokapi/neokapi/core/model"
)

// TableSizes stands between a reader and its stream, and writes on the blocks
// what they cannot tell about a table on their own: how many rows follow the
// last one with text (model.CellPosition.Rows), which empty cells have a colour
// (model.CellPosition.Blanks), and which tables have no text at all
// (model.StructureAnnotation.TablesBefore and TablesAfter). A consumer that
// keeps blocks and no groups, such as a server, draws the table from them.
//
// The last block is held back until the next one, or the end of the layer, says
// what followed it. Everything else passes in the order it came.
//
// It reads the table and table-row groups a reader emits. A reader that emits
// none calls OpenTable, Row and CloseTable itself. Worksheets
// (model.PropTableSheet) are left alone.
type TableSizes struct {
	// send reports whether the stream still takes parts.
	send func(*model.Part) bool
	// held is the last block and the parts after it, or what waits for the end
	// of a table (Hold).
	held []*model.Part
	last *model.Block
	// in is the innermost table last stands in.
	in     *openTable
	tables []*openTable
	groups []groupKind
	// before is the tables with no text at the start of the document, whose
	// first block has not come yet.
	before []model.TableSize
	holds  int
}

type groupKind int

const (
	groupOther groupKind = iota
	groupTable
	groupRow
)

type openTable struct {
	// group is the table's group, whose reader may not know the number of
	// columns before the last row.
	group         *model.GroupStart
	columns, rows int
	sheet, text   bool
	// blanks are the colours of the empty cells since the last block, and room is
	// how many more of them the table may record.
	blanks []model.BlankFill
	room   int
}

// mostHeld is how many parts are held back for one block. Past it the block goes
// on, and a table with no text behind it is recorded on the next block.
const mostHeld = 4096

// mostEmpty is how many tables with no text are recorded in one place. A file
// can hold any number of them, and every one is drawn.
const mostEmpty = 100

// mostBlanks is how many colours of empty cells a table with no text records, and
// moreBlanks how many more each block of a table allows. Past it they are
// dropped, and the cells are drawn without a colour.
const mostBlanks, moreBlanks = 1000, 20

// NewTableSizes writes to ch until ctx is done. The reader calls Flush at the end
// of its document.
func NewTableSizes(ctx context.Context, ch chan<- model.PartResult) *TableSizes {
	return &TableSizes{send: func(p *model.Part) bool {
		select {
		case ch <- model.PartResult{Part: p}:
			return true
		case <-ctx.Done():
			return false
		}
	}}
}

// Emit takes the reader's next part.
func (t *TableSizes) Emit(p *model.Part) bool {
	switch p.Type {
	case model.PartGroupStart:
		g, _ := p.Resource.(*model.GroupStart)
		kind := groupOther
		if g != nil {
			switch g.Type {
			case model.RoleTable, model.RoleIndex:
				kind = groupTable
				t.tables = append(t.tables, &openTable{group: g, room: mostBlanks, sheet: g.Properties[model.PropTableSheet] == "true"})
			case "table-row":
				kind = groupRow
				t.Row()
			}
		}
		t.groups = append(t.groups, kind)
	case model.PartGroupEnd:
		if n := len(t.groups); n > 0 {
			if t.groups[n-1] == groupTable {
				t.CloseTable()
			}
			t.groups = t.groups[:n-1]
		}
	case model.PartBlock:
		if b, ok := p.Resource.(*model.Block); ok {
			return t.block(b, p)
		}
	case model.PartLayerStart, model.PartLayerEnd:
		if t.holds == 0 {
			// A table belongs to the layer it is in.
			t.before = nil
			return t.Flush() && t.send(p)
		}
	}
	if len(t.held) == 0 && t.holds == 0 {
		return t.send(p)
	}
	t.held = append(t.held, p)
	if t.holds == 0 && len(t.held) > mostHeld {
		return t.Flush()
	}
	return true
}

func (t *TableSizes) block(b *model.Block, p *model.Part) bool {
	if t.holds == 0 && !t.Flush() {
		return false
	}
	if len(t.before) > 0 {
		s := structureOf(b)
		s.TablesBefore = t.before
		b.SetStructure(s)
		t.before = nil
	}
	t.last, t.in = b, nil
	for _, table := range t.tables {
		table.text = true
		t.in = table
	}
	if t.in != nil {
		t.in.room += moreBlanks
		t.in.colorBlanks(b)
	}
	t.held = append(t.held, p)
	return true
}

// colorBlanks records the colours of the empty cells since the last block on b.
func (o *openTable) colorBlanks(b *model.Block) {
	if s := structureOf(b); len(o.blanks) > 0 && s.Cell != nil {
		s.Cell.Blanks = append(s.Cell.Blanks, o.blanks...)
		o.blanks = nil
	}
}

// Blank records the colour of an empty cell of the innermost open table. The
// numbers are the document's own (model.LimitPlace). A reader calls it where the
// cell stands among the blocks. The colour of a cell with text is on its blocks
// (model.AppearanceAnnotation.CellBackground).
func (t *TableSizes) Blank(row, column, columns int, background model.Color) {
	fill, ok := model.NewBlankFill(row, column, columns, background)
	if !ok || len(t.tables) == 0 {
		return
	}
	table := t.tables[len(t.tables)-1]
	if n := len(table.blanks); n > 0 {
		before := &table.blanks[n-1]
		if before.Row == fill.Row && before.Background == fill.Background && before.End() == fill.Column {
			before.Columns = fill.End() - before.Column
			return
		}
	}
	if table.room == 0 {
		return
	}
	table.room--
	table.blanks = append(table.blanks, fill)
}

// OpenTable begins a table that has columns columns, 0 when the document does
// not say.
func (t *TableSizes) OpenTable(columns int) {
	t.tables = append(t.tables, &openTable{columns: columns, room: mostBlanks})
}

// Row begins the next row of the innermost open table.
func (t *TableSizes) Row() {
	if n := len(t.tables); n > 0 {
		t.tables[n-1].rows++
	}
}

// CloseTable ends the innermost open table.
func (t *TableSizes) CloseTable() {
	n := len(t.tables)
	if n == 0 {
		return
	}
	table := t.tables[n-1]
	t.tables = t.tables[:n-1]
	if table.group != nil {
		table.columns = table.group.TableColumns()
	}
	switch {
	case table.sheet || table.rows > model.MaxTableRows || table.columns > model.MaxTableColumns:
	case table.text:
		if t.last == nil || t.in != table {
			return
		}
		if s := structureOf(t.last); s.Cell != nil && table.rows > s.Cell.Row {
			s.Cell.Rows = table.rows
		}
		table.colorBlanks(t.last)
	case n > 1 || table.rows == 0 || table.columns < 1:
		// A table with no text inside another one leaves its cell empty, and one
		// with no size has nothing to draw.
	default:
		size := model.TableSize{Rows: table.rows, Columns: table.columns, Blanks: table.blanks}
		if t.last == nil {
			if len(t.before) < mostEmpty {
				t.before = append(t.before, size)
			}
			return
		}
		if s := structureOf(t.last); len(s.TablesAfter) < mostEmpty {
			s.TablesAfter = append(s.TablesAfter, size)
			t.last.SetStructure(s)
		}
	}
}

// Hold keeps every part back until Release, for a reader that goes on changing
// the blocks of a table until the table ends. Calls nest.
func (t *TableSizes) Hold() { t.holds++ }

// Release ends a Hold.
func (t *TableSizes) Release() { t.holds = max(t.holds-1, 0) }

// Flush sends on what is held back. A reader calls it at the end of its
// document.
func (t *TableSizes) Flush() bool {
	held := t.held
	t.held, t.last, t.in = nil, nil, nil
	for _, p := range held {
		if !t.send(p) {
			return false
		}
	}
	return true
}

func structureOf(b *model.Block) *model.StructureAnnotation {
	if s, ok := b.Structure(); ok && s != nil {
		return s
	}
	return &model.StructureAnnotation{}
}
