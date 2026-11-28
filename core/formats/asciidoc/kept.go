package asciidoc

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

var _ format.ContentKeeper = (*Writer)(nil)

// blockTypeCell is the block type of a table cell.
const blockTypeCell = "table-cell"

// spaceRef is the attribute reference AsciiDoc replaces with a space. A space
// at the start of a block's text cannot be written as a space: a line that
// starts with one is a literal paragraph, and the white space after a
// section, list or admonition marker and around the text of a table cell
// separates the marker from the text. So the writer writes that space as
// spaceRef, and the reader reads spaceRef there as the space.
const spaceRef = "{sp}"

// proseTypes are the block types whose content is a line of prose, or
// several for a paragraph. A literal or listing block is not one of them: it
// is kept whole.
var proseTypes = map[string]bool{
	"title":       true,
	"heading":     true,
	"paragraph":   true,
	"list-item":   true,
	"admonition":  true,
	"block-title": true,
	blockTypeCell: true,
}

// KeptRuns implements format.ContentKeeper. A block of prose starts after its
// marker and ends at its line, so it holds no line break at either end and no
// tab at its start. A table cell holds no tab at its end either, because the
// white space before the next cell separator is not its text. The
// alternative text of a block image is one line, with no line break at an
// end. Every other block is kept whole. A space at an end is kept in all of
// them (see spaceRef).
//
// Content can hold spaceRef as an inline code where the reader gives the
// space: a translation stored when the reader gave the reference as a code
// everywhere does. The file holds that code as the space, so it is kept as
// the space, and such a translation compares equal to the file that holds it.
func (w *Writer) KeptRuns(b *model.Block, runs []model.Run) []model.Run {
	switch {
	case b == nil:
		return runs
	case b.Type == blockTypeAlt:
		return format.TrimRunEdges(runs, "\r\n")
	case b.Type == blockTypeCell:
		return spaceRefsAsSpaces(format.TrimRunEdges(runs, "\t\r\n"), true)
	case proseTypes[b.Type]:
		return spaceRefsAsSpaces(format.TrimRunEnd(format.TrimRunStart(runs, "\t\r\n"), "\r\n"), false)
	}
	return runs
}

// spaceRefsAsSpaces returns runs with a spaceRef code at the start, and at
// the end when atEnd is set, as the space the reader gives for it there. runs
// itself is not changed.
func spaceRefsAsSpaces(runs []model.Run, atEnd bool) []model.Run {
	isRef := func(r model.Run) bool { return r.Ph != nil && r.Ph.Data == spaceRef }
	first := len(runs) > 0 && isRef(runs[0])
	last := atEnd && len(runs) > 1 && isRef(runs[len(runs)-1])
	if !first && !last {
		return runs
	}
	out := slices.Clone(runs)
	if first {
		out[0] = model.TextR(" ")
	}
	if last {
		out[len(out)-1] = model.TextR(" ")
	}
	return out
}

// readEdgeSpaces returns the runs of a prose block's text, with spaceRef at
// an end the writer spells that way read as the space it stands for.
func readEdgeSpaces(blockType, text string) []model.Run {
	if !proseTypes[blockType] {
		return parseInline(text)
	}
	var before, after string
	if rest, ok := strings.CutPrefix(text, spaceRef); ok {
		before, text = " ", rest
	}
	if blockType == blockTypeCell {
		// A backslash before the reference makes it text.
		if rest, ok := strings.CutSuffix(text, spaceRef); ok && !strings.HasSuffix(rest, `\`) {
			after, text = " ", rest
		}
	}
	b := newRunBuilder()
	b.AddText(before)
	for _, r := range parseInline(text) {
		if r.Text != nil {
			b.AddText(r.Text.Text)
			continue
		}
		b.runs = append(b.runs, r)
	}
	b.AddText(after)
	return b.Runs()
}

// spellEdgeSpaces writes a space at an end of a prose block's text as
// spaceRef where the document cannot hold it as a space: at the start of
// every prose block, and at the end of a table cell.
func spellEdgeSpaces(blockType, text string) string {
	if !proseTypes[blockType] {
		return text
	}
	if rest, ok := strings.CutPrefix(text, " "); ok {
		text = spaceRef + rest
	}
	if blockType == blockTypeCell {
		if rest, ok := strings.CutSuffix(text, " "); ok {
			text = rest + spaceRef
		}
	}
	return text
}
