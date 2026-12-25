package format

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

// staged is a reader that emits through TableSizes, and what came out.
type staged struct {
	*TableSizes
	groups []string
	n      int
	out    []*model.Part
	// most is the largest number of parts held back at once.
	most int
}

func newStaged() *staged {
	s := &staged{}
	s.TableSizes = &TableSizes{send: func(p *model.Part) bool {
		s.out = append(s.out, p)
		return true
	}}
	return s
}

func (s *staged) emit(kind model.PartType, r model.Resource) {
	s.Emit(&model.Part{Type: kind, Resource: r})
	s.most = max(s.most, len(s.held))
}

func (s *staged) open(kind string, props map[string]string) {
	s.n++
	id := fmt.Sprintf("g%d", s.n)
	s.groups = append(s.groups, id)
	s.emit(model.PartGroupStart, &model.GroupStart{ID: id, Name: kind, Type: kind, Properties: props})
}

func (s *staged) close(n int) {
	for range n {
		last := len(s.groups) - 1
		s.emit(model.PartGroupEnd, &model.GroupEnd{ID: s.groups[last]})
		s.groups = s.groups[:last]
	}
}

func (s *staged) table(columns int) {
	s.open(model.RoleTable, map[string]string{model.PropTableColumns: strconv.Itoa(columns)})
}

// rows emits n rows with nothing in them.
func (s *staged) rows(n int) {
	for range n {
		s.open("table-row", nil)
		s.close(1)
	}
}

func (s *staged) empty(rows, columns int) {
	s.table(columns)
	s.rows(rows)
	s.close(1)
}

func (s *staged) text(row, column int) *model.Block {
	s.n++
	b := model.NewBlock(fmt.Sprintf("b%d", s.n), "x")
	b.Name = b.ID
	if row > 0 {
		grid := model.NewGridOf("t", 0)
		grid.Place(b, row, column)
	}
	s.emit(model.PartBlock, b)
	return b
}

func tablesOf(b *model.Block) (before, after []model.TableSize) {
	if s, ok := b.Structure(); ok && s != nil {
		return s.TablesBefore, s.TablesAfter
	}
	return nil, nil
}

func rowsOf(b *model.Block) int {
	s, _ := b.Structure()
	return s.Cell.Rows
}

func TestTableSizes_RowsAfterTheLastText(t *testing.T) {
	s := newStaged()
	s.table(2)
	s.open("table-row", nil)
	first, last := s.text(1, 1), s.text(1, 2)
	s.close(1)
	s.rows(4)
	s.close(1)

	s.table(2)
	s.rows(3)
	s.open("table-row", nil)
	full := s.text(4, 1)
	s.close(2)
	after := s.text(0, 0)
	assert.True(t, s.Flush())

	assert.Zero(t, rowsOf(first), "only the last text of a table says it")
	assert.Equal(t, 5, rowsOf(last))
	assert.Zero(t, rowsOf(full), "no row follows the last text")
	before, _ := tablesOf(after)
	assert.Empty(t, before)
}

func TestTableSizes_TablesWithNoText(t *testing.T) {
	s := newStaged()
	s.emit(model.PartLayerStart, &model.Layer{ID: "body"})
	s.empty(1, 1)
	s.empty(2, 3)
	first := s.text(0, 0)
	s.empty(7, 2)
	s.empty(0, 2) // no rows
	s.empty(2, 0) // the document does not say how wide it is
	s.empty(1, model.MaxTableColumns+1)
	second := s.text(0, 0)
	s.empty(4, 4)
	s.emit(model.PartLayerEnd, &model.Layer{ID: "body"})
	s.emit(model.PartLayerStart, &model.Layer{ID: "footer"})
	s.empty(9, 9)
	s.emit(model.PartLayerEnd, &model.Layer{ID: "footer"})
	s.emit(model.PartLayerStart, &model.Layer{ID: "notes"})
	note := s.text(0, 0)
	s.emit(model.PartLayerEnd, &model.Layer{ID: "notes"})
	assert.True(t, s.Flush())

	before, after := tablesOf(first)
	assert.Equal(t, []model.TableSize{{Rows: 1, Columns: 1}, {Rows: 2, Columns: 3}}, before)
	assert.Equal(t, []model.TableSize{{Rows: 7, Columns: 2}}, after)
	before, after = tablesOf(second)
	assert.Empty(t, before)
	assert.Equal(t, []model.TableSize{{Rows: 4, Columns: 4}}, after)
	before, after = tablesOf(note)
	assert.Empty(t, before, "a table of the footer is not one of the notes")
	assert.Empty(t, after)
}

func TestTableSizes_TablesInsideCells(t *testing.T) {
	s := newStaged()
	s.table(2)
	s.open("table-row", nil)
	outer := s.text(1, 1)
	s.empty(2, 2)
	s.close(1)
	s.rows(1)
	s.close(1)
	assert.True(t, s.Flush())
	_, after := tablesOf(outer)
	assert.Empty(t, after, "a table with no text leaves its cell empty")
	assert.Equal(t, 2, rowsOf(outer), "the rows of the table inside are not its own")
}

func TestTableSizes_Worksheet(t *testing.T) {
	s := newStaged()
	s.open(model.RoleTable, map[string]string{model.PropTableColumns: "2", model.PropTableSheet: "true"})
	s.open("table-row", nil)
	b := s.text(1, 1)
	s.close(1)
	s.rows(1000)
	s.close(1)
	assert.True(t, s.Flush())
	assert.Zero(t, rowsOf(b))
}

func TestTableSizes_ReaderWithoutGroups(t *testing.T) {
	s := newStaged()
	s.OpenTable(3)
	s.Row()
	b := s.text(1, 1)
	s.Row()
	s.Row()
	s.CloseTable()
	s.OpenTable(1)
	s.Row()
	s.CloseTable()
	s.CloseTable() // one more than was opened
	assert.True(t, s.Flush())
	assert.Equal(t, 3, rowsOf(b))
	_, after := tablesOf(b)
	assert.Equal(t, []model.TableSize{{Rows: 1, Columns: 1}}, after)
}

// The parts leave in the order they came, whatever is held back.
func TestTableSizes_KeepsTheOrder(t *testing.T) {
	s := newStaged()
	var want []*model.Part
	put := func(p *model.Part) {
		want = append(want, p)
		s.Emit(p)
	}
	block := func(id string) *model.Part {
		return &model.Part{Type: model.PartBlock, Resource: model.NewBlock(id, id)}
	}
	group := func(id, kind string) *model.Part {
		return &model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: id, Type: kind}}
	}
	end := &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{}}
	put(&model.Part{Type: model.PartLayerStart, Resource: &model.Layer{ID: "l"}})
	put(&model.Part{Type: model.PartData, Resource: &model.Data{ID: "d"}})
	put(block("a"))
	assert.Len(t, s.out, 2, "the last block waits for what follows it")
	put(group("t", model.RoleTable))
	s.Hold()
	put(group("r", "table-row"))
	put(block("b"))
	put(block("c"))
	assert.Len(t, s.out, 2, "every block of the table waits for its end")
	put(end)
	s.Release()
	put(end)
	put(block("d"))
	put(&model.Part{Type: model.PartLayerEnd, Resource: &model.Layer{ID: "l"}})
	assert.Equal(t, want, s.out)
}

// A document can have any number of tables and of empty rows. What is held back
// and what is recorded stay small.
func TestTableSizes_Bounds(t *testing.T) {
	s := newStaged()
	for range 3 * mostEmpty {
		s.empty(1, 1)
	}
	b := s.text(0, 0)
	for range 3 * mostEmpty {
		s.empty(1, 1)
	}
	assert.True(t, s.Flush())
	before, after := tablesOf(b)
	assert.Len(t, before, mostEmpty)
	assert.Len(t, after, mostEmpty)

	s = newStaged()
	s.table(1)
	s.open("table-row", nil)
	b = s.text(1, 1)
	s.close(1)
	s.rows(10 * mostHeld)
	s.close(1)
	late := s.text(0, 0)
	assert.True(t, s.Flush())
	assert.LessOrEqual(t, s.most, mostHeld+1)
	assert.Zero(t, rowsOf(b), "the block went on before the end of its table")
	before, _ = tablesOf(late)
	assert.Empty(t, before)
	assert.Len(t, s.out, 2+2*(10*mostHeld+1)+2)
}

// The colour of an empty cell stands on the next block of its table, or on the
// last one, and on the size of a table with no text.
func TestTableSizes_ColorsOfEmptyCells(t *testing.T) {
	blue, red := model.RGB(0, 0, 255), model.RGB(255, 0, 0)
	s := newStaged()
	s.text(0, 0)
	s.table(4)
	s.open("table-row", nil)
	s.Blank(1, 1, 1, blue)
	first := s.text(1, 2)
	s.Blank(1, 3, 1, blue)
	s.Blank(1, 4, 1, blue) // one with its neighbour
	s.close(1)
	s.open("table-row", nil)
	s.Blank(2, 1, 1, red)
	s.Blank(2, 2, 1, blue) // another colour
	s.Blank(2, 4, 1, blue) // not beside it
	last := s.text(3, 1)
	s.Blank(3, 2, 2, red) // a merged one
	s.Blank(3, 4, 1, model.Color{})
	s.Blank(0, 4, 1, red)
	s.Blank(3, model.MaxTableColumns+1, 1, red)
	s.close(2)
	s.table(2)
	s.open("table-row", nil)
	s.Blank(1, 1, 1, red)
	s.Blank(1, 2, 1, red)
	s.close(2)
	s.Blank(1, 1, 1, red) // in no table
	s.Flush()

	blanks := func(b *model.Block) []model.BlankFill {
		at, _ := b.Structure()
		return at.Cell.Blanks
	}
	assert.Equal(t, []model.BlankFill{{Row: 1, Column: 1, Background: blue}}, blanks(first))
	assert.Equal(t, []model.BlankFill{
		{Row: 1, Column: 3, Columns: 2, Background: blue},
		{Row: 2, Column: 1, Background: red},
		{Row: 2, Column: 2, Background: blue},
		{Row: 2, Column: 4, Background: blue},
		{Row: 3, Column: 2, Columns: 2, Background: red},
	}, blanks(last))
	_, after := tablesOf(last)
	assert.Equal(t, []model.TableSize{{Rows: 1, Columns: 2, Blanks: []model.BlankFill{{Row: 1, Column: 1, Columns: 2, Background: red}}}}, after)
}

// A table of far more coloured empty cells than texts keeps some of the colours.
func TestTableSizes_ColorsAreLimited(t *testing.T) {
	const rows = 50_000
	s := newStaged()
	s.Hold()
	s.table(2)
	b := s.text(1, 1)
	for r := range rows {
		s.open("table-row", nil)
		s.Blank(r+2, 1, 1, model.RGB(0, 0, uint8(r)))
		s.close(1)
	}
	s.close(1)
	s.Release()
	s.Flush()
	at, _ := b.Structure()
	assert.Len(t, at.Cell.Blanks, mostBlanks+moreBlanks)
	assert.Equal(t, rows, at.Cell.Rows)
}
