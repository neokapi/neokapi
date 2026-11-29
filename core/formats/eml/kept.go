package eml

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

var _ format.ContentKeeper = (*Writer)(nil)

// subjectField is the name of the block that holds the Subject header.
const subjectField = "subject"

// KeptRuns implements format.ContentKeeper. A header value is one line, so
// the subject holds no line break at its ends, nor the white space beyond
// one (format.TrimEdgeLines), and the writer writes it without them. A line
// break inside it still refuses the message. The reader reads a body's line
// breaks as line feeds, so a carriage return before a line feed is not kept,
// nor one at the end of the body, where the line break before the next
// boundary follows it.
func (w *Writer) KeptRuns(b *model.Block, runs []model.Run) []model.Run {
	switch {
	case b == nil:
		return runs
	case b.ID == subjectField:
		return format.TrimEdgeLines(runs, " \t")
	}
	return format.TrimRunEnd(lineFeeds(runs), "\r")
}

// lineFeeds returns runs with each carriage return before a line feed left
// out, as decodeBody reads a body. runs itself is not changed.
func lineFeeds(runs []model.Run) []model.Run {
	var out []model.Run
	for i, r := range runs {
		if r.Text == nil || !strings.Contains(r.Text.Text, "\r\n") {
			continue
		}
		if out == nil {
			out = slices.Clone(runs)
		}
		t := *r.Text
		t.Text = strings.ReplaceAll(t.Text, "\r\n", "\n")
		out[i].Text = &t
	}
	if out == nil {
		return runs
	}
	return out
}
