package plaintext

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

var _ format.ContentKeeper = (*Writer)(nil)

// propSpliceMarker is the property a block read in splice mode carries.
const propSpliceMarker = "splice-marker"

// KeptRuns implements format.ContentKeeper.
//
// A line holds no line break: the line break ends it, and the white space
// after the last line break at an end of the content is a line of its own.
// So a block read by line holds no line break at its ends, nor the white
// space beyond one (format.TrimEdgeLines). A paragraph ends at a blank line,
// so it holds no line break at its ends; the spaces and tabs of its first and
// last lines are kept. A block of spliced lines keeps its line breaks, which
// the writer writes after a splice marker, as line feeds: a carriage return
// ends a line too, and the reader joins the lines of a block with a line
// feed. The writer writes a translation or an edit as KeptRuns gives it.
func (w *Writer) KeptRuns(b *model.Block, runs []model.Run) []model.Run {
	switch {
	case b == nil:
		return runs
	case b.Properties[propSpliceMarker] != "":
		return lineFeeds(runs)
	case b.Properties[propLine] != "":
		return format.TrimEdgeLines(runs, " \t")
	}
	return format.TrimRunEdges(runs, "\r\n")
}

// crAsLF reads a carriage return, alone or before a line feed, as a line feed.
var crAsLF = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// lineFeeds returns runs with each carriage return in their text read as the
// line feed that joins the lines of a spliced block. runs itself is not
// changed.
func lineFeeds(runs []model.Run) []model.Run {
	var out []model.Run
	for i, r := range runs {
		if r.Text == nil || !strings.Contains(r.Text.Text, "\r") {
			continue
		}
		if out == nil {
			out = slices.Clone(runs)
		}
		t := *r.Text
		t.Text = crAsLF.Replace(t.Text)
		out[i].Text = &t
	}
	if out == nil {
		return runs
	}
	return out
}
