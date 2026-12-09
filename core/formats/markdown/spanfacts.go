package markdown

import (
	"github.com/neokapi/neokapi/core/formats/internal/spanmarkup"
	"github.com/neokapi/neokapi/core/model"
)

// markSpanFacts records the span facts a block's inline markup declares: an
// inline code span plays the role of code, and inline HTML records what it
// records in an HTML file (an element's lang=, a <q>, a <cite>). It runs once,
// as the block is sent, so it sees the runs the block is read with.
func markSpanFacts(b *model.Block) {
	if spanmarkup.Recorded(b) {
		return
	}
	model.PairedCodeSpans(b.SourceRuns(), func(open *model.PcOpenRun, inner model.Anchor) {
		if open.SubType == "md:code" {
			b.MarkSpanRole(inner, model.SpanRoleCode)
		}
	})
	spanmarkup.MarkSplit(b, func(r model.Run) (string, bool) {
		if r.PcOpen != nil && r.PcOpen.SubType == "md:html-inline" {
			return r.PcOpen.Data, true
		}
		return "", false
	})
}
