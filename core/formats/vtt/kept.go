package vtt

import (
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

var _ format.ContentKeeper = (*Writer)(nil)

// KeptRuns implements format.ContentKeeper. A cue's text ends at the blank
// line after it, and a line of white space is blank, so a cue holds no line
// break at its end, nor the white space after one. Its first line starts
// after the timing line, so it holds no line break at its start either
// (format.TrimEdgeLines). A space or a tab on the first or the last line of
// the text is kept, as is a line break inside it.
func (w *Writer) KeptRuns(b *model.Block, runs []model.Run) []model.Run {
	if b == nil {
		return runs
	}
	return format.TrimEdgeLines(runs, " \t")
}
