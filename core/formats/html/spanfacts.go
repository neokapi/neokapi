package html

import (
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"golang.org/x/net/html"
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
		if lang := languageOfStartTag(open.Data); lang != "" {
			b.MarkSpanLanguage(inner, lang)
		}
		if role, ok := inlineRoles[strings.TrimPrefix(open.SubType, "html:")]; ok {
			b.MarkSpanRole(inner, role)
		}
	})
}

// languageOfStartTag reads the language an inline element's raw start tag
// declares, such as `<span lang="fr">`: xml:lang= wins over lang=, as in
// extractLangFromToken. It answers "" when the tag declares none or is not a
// start tag. The tokenizer reads the tag, so attribute names match whole and
// case-insensitively, and the value is never sliced out by hand.
func languageOfStartTag(raw string) string {
	z := html.NewTokenizer(strings.NewReader(raw))
	if tt := z.Next(); tt != html.StartTagToken && tt != html.SelfClosingTagToken {
		return ""
	}
	tok := z.Token()
	lang := ""
	for _, a := range tok.Attr {
		name := strings.ToLower(a.Key)
		if a.Namespace != "" {
			name = strings.ToLower(a.Namespace) + ":" + name
		}
		switch v := strings.TrimSpace(a.Val); name {
		case "xml:lang":
			if v != "" {
				return v
			}
		case "lang":
			if lang == "" {
				lang = v
			}
		}
	}
	return lang
}
