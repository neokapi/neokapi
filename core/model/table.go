package model

import "strconv"

// TablePlace is where a cell stands in its table and how far it reaches.
type TablePlace struct {
	// Row and Column count from 1, and are 0 where nobody says which they are.
	Row, Column int
	// Columns and Rows are how many the cell covers, at least 1.
	Columns, Rows int
}

// LimitPlace is what a document says of a cell, held to the largest table there
// is. A document can claim any number, and a reader or writer that loops up to
// one, or multiplies by it, must take it from here: a row or column no table has
// is an unknown one, and no cell reaches past the largest table.
func LimitPlace(row, column, columns, rows int) TablePlace {
	p := TablePlace{Row: within(row, MaxTableRows), Column: within(column, MaxTableColumns)}
	p.Columns = min(max(columns, 1), MaxTableColumns+1-max(p.Column, 1))
	p.Rows = min(max(rows, 1), MaxTableRows+1-max(p.Row, 1))
	return p
}

// within is n where it is from 1 to most, and 0 for any other number.
func within(n, most int) int {
	if n < 1 || n > most {
		return 0
	}
	return n
}

// TablePlace is where b says it stands in its table, within the limits of
// LimitPlace. A block that states only a "column" property, counted from 0, has
// that column.
func (b *Block) TablePlace() TablePlace {
	row, column, columns, rows := 0, 0, 0, 0
	s, ok := b.Structure()
	if ok && s != nil {
		columns, rows = s.ColSpan, s.RowSpan
	}
	if ok && s != nil && s.Cell != nil {
		row, column = s.Cell.Row, s.Cell.Column
	} else if n, err := strconv.Atoi(b.Properties["column"]); err == nil && n < MaxTableColumns {
		column = n + 1
	}
	return LimitPlace(row, column, columns, rows)
}

// TableColumns is how many columns the table of the group has, 0 where the group
// does not say, or says more than a table can have.
func (g *GroupStart) TableColumns() int { return g.columnProperty(PropTableColumns) }

// NestedColumn is the column of the cell the table of the group stands in, 0
// where it stands in none or nobody says which.
func (g *GroupStart) NestedColumn() int { return g.columnProperty(PropNestedColumn) }

func (g *GroupStart) columnProperty(name string) int {
	if g == nil {
		return 0
	}
	n, _ := strconv.Atoi(g.Properties[name])
	return within(n, MaxTableColumns)
}

// Exists reports whether a table can have the size.
func (s TableSize) Exists() bool {
	return within(s.Rows, MaxTableRows) > 0 && within(s.Columns, MaxTableColumns) > 0
}

// CheckedBlanks returns the fills with a colour, and a place a table can have,
// for everything that draws them. They can come from another machine.
func CheckedBlanks(fills []BlankFill) []BlankFill {
	var out []BlankFill
	for _, f := range fills {
		if f, ok := NewBlankFill(f.Row, f.Column, f.Columns, f.Background); ok {
			out = append(out, f)
		}
	}
	return out
}

// NewBlankFill is the colour of an empty cell, and false for no colour or for a
// place no table has. The numbers are the document's own (LimitPlace).
func NewBlankFill(row, column, columns int, background Color) (BlankFill, bool) {
	at := LimitPlace(row, column, columns, 1)
	background = background.checked()
	if at.Row == 0 || at.Column == 0 || background == (Color{}) {
		return BlankFill{}, false
	}
	f := BlankFill{Row: at.Row, Column: at.Column, Background: background}
	if at.Columns > 1 {
		f.Columns = at.Columns
	}
	return f, true
}

// End is the column after the last one of the cells.
func (f BlankFill) End() int { return f.Column + max(f.Columns, 1) }

// Grid places the blocks of one table: a reader keeps one for the table it is
// reading. The zero Grid is one whose document does not say how wide it is.
type Grid struct {
	table   string
	columns int
}

// NewGrid is the grid of a table that has columns columns. A document can claim
// any number: one below 1 is no width, and none is wider than MaxTableColumns.
func NewGrid(columns int) Grid {
	return Grid{columns: min(max(columns, 0), MaxTableColumns)}
}

// NewGridOf is the grid of the table whose group is group, for a reader that
// does not give every block a name of its own.
func NewGridOf(group string, columns int) Grid {
	g := NewGrid(columns)
	g.table = group
	return g
}

// Properties are the properties of the table's group, which say how wide it is.
func (g *Grid) Properties() map[string]string {
	if g.columns == 0 {
		return nil
	}
	return map[string]string{PropTableColumns: strconv.Itoa(g.columns)}
}

// Place records that b sits at row and column of the table, counting from 1.
// b already has its Name. A position no table has is not recorded.
func (g *Grid) Place(b *Block, row, column int) { g.PlaceMerged(b, row, column, 1, 1) }

// PlaceMerged is Place for a cell that covers columns columns and rows rows. The
// numbers are the document's own (see LimitPlace). A cell that is placed again,
// in a table made of part of its sheet, still shows the text it did.
func (g *Grid) PlaceMerged(b *Block, row, column, columns, rows int) {
	at := LimitPlace(row, column, columns, rows)
	s := b.structureOrNew()
	if at.Row > 0 && at.Column > 0 {
		if g.table == "" {
			g.table = b.Name
		}
		cell := &CellPosition{Table: g.table, Row: at.Row, Column: at.Column, Columns: g.columns}
		if s.Cell != nil {
			cell.Others, cell.Repeats = s.Cell.Others, s.Cell.Repeats
		}
		s.Cell = cell
	}
	if at.Columns > 1 {
		s.ColSpan = at.Columns
	}
	if at.Rows > 1 {
		s.RowSpan = at.Rows
	}
	if s.Cell != nil || s.ColSpan > 0 || s.RowSpan > 0 {
		b.SetStructure(s)
	}
}

// MergedCells keeps the places of a table that its merged cells cover, for a
// format that gives the cells of a row in order. Rows come in order too.
//
// The work follows the cells there are, whatever they claim: once a table has
// asked for far more covered places than it has cells, a cell covers itself
// alone.
type MergedCells struct {
	// until is, for a column, the first row that no cell above reaches.
	until        map[int]int
	cells, steps int
}

// Add records a cell. One whose row or column nobody knows covers nothing.
func (m *MergedCells) Add(at TablePlace) {
	m.cells++
	if at.Rows <= 1 || at.Row == 0 || at.Column == 0 {
		return
	}
	for c := at.Column; c < at.Column+at.Columns && m.step(); c++ {
		if m.until == nil {
			m.until = map[int]int{}
		}
		m.until[c] = at.Row + at.Rows
	}
}

// Free is the first column of row, from column on, that no cell above covers,
// and end where there is none before it.
func (m *MergedCells) Free(row, column, end int) int {
	for column < end && m.until[column] > row && m.step() {
		column++
	}
	return column
}

// Clear forgets the cells above.
func (m *MergedCells) Clear() { clear(m.until) }

func (m *MergedCells) step() bool {
	if m.steps++; m.steps > 20*m.cells+1000 {
		m.Clear()
		return false
	}
	return true
}
