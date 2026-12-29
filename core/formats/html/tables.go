package html

import (
	"bytes"
	"slices"
	"strconv"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// HTML gives a cell no more columns and rows than these, whatever its colspan
// and rowspan say (HTML §4.9.12, "algorithm for processing rows").
const (
	mostCellColumns = 1000
	mostCellRows    = 65534
)

// tablePlaces follows the tables and the lists of a page as its elements start and
// end, and records on a block the cell it stands in and its number in a list. Both readers use it: the page may
// leave out the end tags HTML makes optional, as the tokenizer meets it.
type tablePlaces struct {
	// sizes is set by the reader that emits no groups, which tells it itself
	// where a table and its rows begin and end.
	sizes *format.TableSizes
	// fills takes the colours of the cells with no text.
	fills *format.TableSizes
	open  []*pageTable
	lists pageLists
	// widths gets how many columns each table has, by where its tag starts in
	// the page. Only tableWidths sets it.
	widths map[int]int
}

type pageTable struct {
	at     int
	grid   model.Grid
	merged model.MergedCells
	// columns is the column the last cell of the widest row starts in. A cell
	// that says it covers more has no cell beside it there to line up with.
	columns int
	row     int
	// next is the first column of the row after the cells so far.
	next  int
	inRow bool
	// inside is whether a cell or the caption is open, and cell is that cell,
	// the zero place for the caption.
	inside bool
	cell   model.TablePlace
	// text says that something is in the open cell, and color is its colour.
	text  bool
	color model.Color
	// down are the cells with no text and a colour that reach into the rows after
	// theirs.
	down []filledCell
}

type filledCell struct {
	model.TablePlace
	color model.Color
}

// mostDown is how many cells of a table with no text are followed into the rows
// they cover.
const mostDown = 200

func (t *tablePlaces) top() *pageTable {
	if n := len(t.open); n > 0 {
		return t.open[n-1]
	}
	return nil
}

// startTable begins a table with columns columns, whose tag starts at at.
func (t *tablePlaces) startTable(at, columns int) *pageTable {
	if top := t.top(); top != nil && !top.inside {
		// A table can only stand in a cell or a caption of another one.
		t.end(atom.Table)
	}
	table := &pageTable{at: at, grid: model.NewGrid(columns)}
	t.open = append(t.open, table)
	if t.sizes != nil {
		t.sizes.OpenTable(columns)
	}
	return table
}

// start takes the start tag of any element but a table.
func (t *tablePlaces) start(a atom.Atom, attr attrFunc) {
	t.lists.start(a, attr)
	table := t.top()
	if table == nil {
		return
	}
	switch a {
	case atom.Caption:
		t.endCell(table)
		table.inside = true
		table.cell = model.TablePlace{}
	case atom.Thead, atom.Tbody, atom.Tfoot:
		// A cell reaches no further than the rows it stands among.
		t.endCell(table)
		table.merged.Clear()
		table.inRow, table.down = false, nil
	case atom.Tr:
		t.endCell(table)
		table.row++
		t.colorDown(table)
		table.next = 1
		table.inRow, table.inside = true, false
		if t.sizes != nil {
			t.sizes.Row()
		}
	case atom.Td, atom.Th:
		if !table.inRow {
			t.start(atom.Tr, attr)
		}
		t.endCell(table)
		columns, rows := cellSpans(attr)
		column := table.merged.Free(table.row, table.next, model.MaxTableColumns+1)
		c := model.LimitPlace(table.row, column, columns, rows)
		table.next = column + c.Columns
		table.columns = max(table.columns, c.Column)
		table.cell, table.inside = c, true
		if c.Column > 0 {
			table.merged.Add(c)
		}
	}
}

// end takes an end tag.
func (t *tablePlaces) end(a atom.Atom) {
	t.lists.end(a)
	table := t.top()
	if table == nil {
		return
	}
	switch a {
	case atom.Td, atom.Th, atom.Caption:
		t.endCell(table)
	case atom.Tr:
		t.endCell(table)
		table.inRow = false
	case atom.Thead, atom.Tbody, atom.Tfoot:
		t.endCell(table)
		table.inRow, table.down = false, nil
	case atom.Table:
		t.endCell(table)
		t.open = t.open[:len(t.open)-1]
		if t.sizes != nil {
			t.sizes.CloseTable()
		}
		if t.widths != nil {
			t.widths[table.at] = table.columns
		}
	}
}

// colorCell says what colour the cell that was just opened has.
func (t *tablePlaces) colorCell(c model.Color) {
	if table := t.top(); table != nil && table.inside {
		table.color = c
	}
}

// endCell ends the open cell, if there is one. The colour of one with no text
// goes with the size of the table.
func (t *tablePlaces) endCell(table *pageTable) {
	if t.fills != nil && table.inside && !table.text && table.color != (model.Color{}) && table.cell.Column > 0 {
		c := filledCell{table.cell, table.color}
		t.fills.Blank(table.row, c.Column, c.Columns, c.color)
		if c.Rows > 1 && len(table.down) < mostDown {
			table.down = append(table.down, c)
		}
	}
	table.inside, table.text, table.color = false, false, model.Color{}
}

// colorDown gives the row that begins the colours of the cells above that reach
// into it.
func (t *tablePlaces) colorDown(table *pageTable) {
	table.down = slices.DeleteFunc(table.down, func(c filledCell) bool { return c.Row+c.Rows <= table.row })
	for _, c := range table.down {
		t.fills.Blank(table.row, c.Column, c.Columns, c.color)
	}
}

// finish ends the tables the page leaves open.
func (t *tablePlaces) finish() {
	for len(t.open) > 0 {
		t.end(atom.Table)
	}
}

// column is the column of the open cell, 0 outside of one.
func (t *tablePlaces) column() int {
	if table := t.top(); table != nil && table.inside {
		return table.cell.Column
	}
	return 0
}

// place records on b, which has its name, the cell it stands in and its number in
// a list.
func (t *tablePlaces) place(b *model.Block) {
	t.lists.number(b)
	for _, table := range t.open {
		table.text = true
	}
	if t.column() == 0 {
		return
	}
	table := t.top()
	c := table.cell
	table.grid.PlaceMerged(b, c.Row, c.Column, c.Columns, c.Rows)
}

// cellSpans is how many columns and rows a cell covers.
func cellSpans(attr attrFunc) (columns, rows int) {
	across, _ := attr("colspan")
	down, _ := attr("rowspan")
	return min(spanValue(across), mostCellColumns), min(spanValue(down), mostCellRows)
}

// startNode begins the table n of a parsed page and returns the properties of its
// group.
func (t *tablePlaces) startNode(n *html.Node) map[string]string {
	column := t.column()
	props := t.startTable(0, columnsOf(n)).grid.Properties()
	if column > 0 {
		if props == nil {
			props = map[string]string{}
		}
		props[model.PropNestedColumn] = strconv.Itoa(column)
	}
	return props
}

// columnsOf counts the columns of the table n in a parsed page.
func columnsOf(n *html.Node) int {
	var t tablePlaces
	table := t.startTable(0, 0)
	rows := func(parent *html.Node) {
		for tr := parent.FirstChild; tr != nil; tr = tr.NextSibling {
			if tr.DataAtom != atom.Tr {
				continue
			}
			t.start(atom.Tr, nil)
			for td := tr.FirstChild; td != nil; td = td.NextSibling {
				if td.DataAtom == atom.Td || td.DataAtom == atom.Th {
					t.start(td.DataAtom, nodeAttr(td))
				}
			}
		}
	}
	rows(n)
	for part := n.FirstChild; part != nil; part = part.NextSibling {
		switch part.DataAtom {
		case atom.Thead, atom.Tbody, atom.Tfoot:
			t.start(part.DataAtom, nil)
			rows(part)
		}
	}
	return table.columns
}

// tableWidths counts the columns of every table in a page that is read tag by
// tag, by where the table's tag starts. The first block of a table says how wide
// it is, so they are counted before the page is read.
func tableWidths(content []byte) map[int]int {
	if indexBytesInsensitive(content, []byte("<table")) < 0 {
		return nil
	}
	t := tablePlaces{widths: map[int]int{}}
	tokenizer := html.NewTokenizer(bytes.NewReader(content))
	tokenizer.SetMaxBuf(0)
	for at := 0; ; {
		tt := tokenizer.Next()
		start := at
		at += len(tokenizer.Raw())
		switch tt {
		case html.ErrorToken:
			t.finish()
			return t.widths
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := tokenizer.TagName()
			switch a := atom.Lookup(name); a {
			case atom.Table:
				t.startTable(start, 0)
			case atom.Td, atom.Th:
				var attrs []html.Attribute
				if hasAttr {
					attrs = collectTokenAttrs(tokenizer)
				}
				t.start(a, tokenAttr(attrs))
			default:
				t.start(a, nil)
			}
			if tt == html.SelfClosingTagToken {
				t.end(atom.Lookup(name))
			}
		case html.EndTagToken:
			name, _ := tokenizer.TagName()
			t.end(atom.Lookup(name))
		}
	}
}
