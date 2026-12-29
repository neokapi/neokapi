package asciidoc

import "github.com/neokapi/neokapi/core/model"

// markSpanFacts records a code role over the words of each `monospace` pair,
// as the Markdown reader does for a code span.
func markSpanFacts(b *model.Block) {
	model.PairedCodeSpans(b.SourceRuns(), func(open *model.PcOpenRun, inner model.Anchor) {
		if open.Type == "fmt:code" {
			b.MarkSpanRole(inner, model.SpanRoleCode)
		}
	})
}
