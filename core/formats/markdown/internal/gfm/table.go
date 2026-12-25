package gfm

import (
	"bytes"
	"regexp"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// pipedCell is a cell that holds escaped pipes. In a code span the backslash
// of one would read as code, so escapedPipes takes it out.
type pipedCell struct {
	cell        *east.TableCell
	backslashes []int
}

var pipedCells = parser.NewContextKey()

var (
	delimiterLeft   = regexp.MustCompile(`^\s*\:\-+\s*$`)
	delimiterRight  = regexp.MustCompile(`^\s*\-+\:\s*$`)
	delimiterCenter = regexp.MustCompile(`^\s*\:\-+\:\s*$`)
	delimiterNone   = regexp.MustCompile(`^\s*\-+\s*$`)
)

// tableTransformer makes a table of a paragraph whose second or later line is
// a delimiter row.
//
// A row with fewer cells than the delimiter row gets empty ones, as goldmark gives
// it. A table with far more of those than cells keeps its short rows: a line of a
// byte could otherwise ask for a cell in each of a million columns.
type tableTransformer struct{}

func (tableTransformer) Transform(node *ast.Paragraph, reader text.Reader, pc parser.Context) {
	pos := node.Pos()
	lines := node.Lines()
	if lines.Len() < 2 {
		return
	}
	for i := 1; i < lines.Len(); i++ {
		delimiter := lines.At(i)
		alignments := parseDelimiterRow(delimiter.Value(reader.Source()))
		if alignments == nil {
			continue
		}
		header := parseRow(lines.At(i-1), alignments, reader, pc, true)
		for header.ChildCount() < len(alignments) {
			header.AppendChild(header, east.NewTableCell())
		}
		if len(alignments) != header.ChildCount() {
			return
		}
		table := east.NewTable()
		table.Alignments = alignments
		table.SetPos(pos)
		table.AppendChild(table, east.NewTableHeader(header))
		cells, missing := len(alignments), 0
		for j := i + 1; j < lines.Len(); j++ {
			row := parseRow(lines.At(j), alignments, reader, pc, false)
			cells += row.ChildCount()
			missing += len(alignments) - row.ChildCount()
			for missing <= 20*cells+1000 && row.ChildCount() < len(alignments) {
				row.AppendChild(row, east.NewTableCell())
			}
			table.AppendChild(table, row)
		}
		node.Lines().SetSliced(0, i-1)
		node.Parent().InsertAfter(node.Parent(), node, table)
		if node.Lines().Len() == 0 {
			node.Parent().RemoveChild(node.Parent(), node)
		} else {
			last := node.Lines().At(i - 2)
			last.Stop-- // the line break before the table
			node.Lines().Set(i-2, last)
		}
	}
}

// parseRow is the cells that a line holds.
func parseRow(line text.Segment, alignments []east.Alignment, reader text.Reader, pc parser.Context, isHeader bool) *east.TableRow {
	source := reader.Source()
	whole := line
	line = line.TrimLeftSpace(source)
	line = line.TrimRightSpace(source)
	value := line.Value(source)
	row := east.NewTableRow(alignments)
	row.SetPos(whole.Start)

	pos, limit := 0, len(value)
	if len(value) > 0 && value[pos] == '|' {
		pos++
	}
	if len(value) > 0 && value[limit-1] == '|' {
		limit--
	}
	for i := 0; pos < limit; i++ {
		alignment := east.AlignNone
		if i < len(alignments) {
			alignment = alignments[i]
		} else if !isHeader {
			return row
		}

		cell := east.NewTableCell()
		cell.SetPos(whole.Start + pos - whole.Padding)
		cell.Alignment = alignment
		end, escaped := cellEnd(value, pos, limit)
		if len(escaped) > 0 {
			piped := &pipedCell{cell: cell}
			for _, at := range escaped {
				piped.backslashes = append(piped.backslashes, line.Start+at)
			}
			cells, _ := pc.Get(pipedCells).([]*pipedCell)
			pc.Set(pipedCells, append(cells, piped))
		}
		content := text.NewSegment(line.Start+pos, line.Start+end)
		content = content.TrimLeftSpace(source)
		content = content.TrimRightSpace(source)
		cell.Lines().Append(content)
		row.AppendChild(row, cell)
		pos = end + 1
	}
	return row
}

// cellEnd is where the cell that starts at pos ends: at the next pipe without
// a backslash, or at limit. It also answers where the backslashes are that
// escape a pipe.
func cellEnd(value []byte, pos, limit int) (end int, escaped []int) {
	for end = pos; end < limit; end++ {
		if value[end] != '|' {
			continue
		}
		if end == 0 || value[end-1] != '\\' {
			return end, escaped
		}
		escaped = append(escaped, end-1)
	}
	return end, escaped
}

// parseDelimiterRow is how each column of a delimiter row is aligned, or nil
// for any other line.
func parseDelimiterRow(line []byte) []east.Alignment {
	if !isDelimiterRow(line) {
		return nil
	}
	cols := bytes.Split(line, []byte{'|'})
	if util.IsBlank(cols[0]) {
		cols = cols[1:]
	}
	if len(cols) > 0 && util.IsBlank(cols[len(cols)-1]) {
		cols = cols[:len(cols)-1]
	}

	var alignments []east.Alignment
	for _, col := range cols {
		switch {
		case delimiterLeft.Match(col):
			alignments = append(alignments, east.AlignLeft)
		case delimiterRight.Match(col):
			alignments = append(alignments, east.AlignRight)
		case delimiterCenter.Match(col):
			alignments = append(alignments, east.AlignCenter)
		case delimiterNone.Match(col):
			alignments = append(alignments, east.AlignNone)
		default:
			return nil
		}
	}
	return alignments
}

func isDelimiterRow(line []byte) bool {
	if w, _ := util.IndentWidth(line, 0); w > 3 {
		return false
	}
	onlyDashes := true
	for _, b := range line {
		if b != '-' {
			onlyDashes = false
		}
		if !util.IsSpace(b) && b != '-' && b != '|' && b != ':' {
			return false
		}
	}
	return !onlyDashes
}

// escapedPipes takes the backslash of an escaped pipe out of the code spans in
// a table's cells.
type escapedPipes struct{}

func (escapedPipes) Transform(_ *ast.Document, _ text.Reader, pc parser.Context) {
	cells, _ := pc.Get(pipedCells).([]*pipedCell)
	if cells == nil {
		return
	}
	pc.Set(pipedCells, nil)
	for _, piped := range cells {
		_ = ast.Walk(piped.cell, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if entering && n.Kind() == ast.KindCodeSpan {
				dropBackslashes(n, piped.backslashes)
			}
			return ast.WalkContinue, nil
		})
	}
}

// dropBackslashes splits each text of a code span around the backslashes in
// it, given by their place in the source.
func dropBackslashes(code ast.Node, backslashes []int) {
	for c := code.FirstChild(); c != nil; {
		next := c.NextSibling()
		whole, ok := c.(*ast.Text)
		if !ok {
			c = next
			continue
		}
		rest := whole
		for _, pos := range backslashes {
			if pos < whole.Segment.Start || pos >= whole.Segment.Stop {
				continue
			}
			before := ast.NewRawTextSegment(rest.Segment.WithStop(pos))
			after := ast.NewRawTextSegment(rest.Segment.WithStart(pos + 1))
			code.InsertAfter(code, rest, before)
			code.InsertAfter(code, before, after)
			code.RemoveChild(code, rest)
			rest = after
		}
		c = next
	}
}
