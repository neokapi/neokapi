package html

import (
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// inlineRoles are the inline elements whose words play a role a span rule can
// target: a quotation, a citation, code.
var inlineRoles = map[string]model.SpanRole{
	"q":    model.SpanRoleQuotation,
	"cite": model.SpanRoleCitation,
	"code": model.SpanRoleCode,
	"kbd":  model.SpanRoleCode,
	"samp": model.SpanRoleCode,
}

// markSpanFacts records the span facts a block's inline markup declares: the
// language of an element that carries lang= or xml:lang=, and the role of a
// <q>, <cite>, <code>, <kbd> or <samp>. It runs once, as the block is sent, so
// it sees the runs the block is read with.
func markSpanFacts(b *model.Block) {
	if b.OverlayOf(model.OverlayLanguage) != nil || b.OverlayOf(model.OverlayRole) != nil {
		return
	}
	model.PairedCodeSpans(b.SourceRuns(), func(open *model.PcOpenRun, inner model.Anchor) {
		if lang := model.LanguageTagOfMarkup(open.Data); lang != "" {
			b.MarkSpanLanguage(inner, lang)
		}
		if role, ok := inlineRoles[strings.TrimPrefix(open.SubType, "html:")]; ok {
			b.MarkSpanRole(inner, role)
		}
	})
}
