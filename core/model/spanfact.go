package model

import (
	"slices"
	"strings"
)

// Span facts are properties of particular words inside a block: the language
// a phrase is written in, and the role a passage plays (a quotation, a legal
// passage, a product name, a citation, code). They are stand-off overlays like
// every other run-anchored interpretation, so they follow the text through an
// edit (RemapOverlays) and never become a coordinate: governance resolves at
// the block's point, and its span rules then target spans by language or role.

const (
	// OverlayLanguage marks spans written in a language of their own. Each
	// span carries the BCP 47 tag under SpanPropLanguage.
	OverlayLanguage OverlayType = "language"
	// OverlayRole marks spans by the role their words play. Each span carries
	// the role under SpanPropRole.
	OverlayRole OverlayType = "role"
)

// SpanPropLanguage is the span property a language overlay records its tag
// under.
const SpanPropLanguage = "lang"

// SpanPropRole is the span property a role overlay records its role under.
const SpanPropRole = "role"

// SpanRole names what a span of words is.
type SpanRole string

const (
	SpanRoleQuotation   SpanRole = "quotation"
	SpanRoleLegal       SpanRole = "legal"
	SpanRoleProductName SpanRole = "product_name"
	SpanRoleCitation    SpanRole = "citation"
	SpanRoleCode        SpanRole = "code"
)

// SpanRoles lists the roles a span may carry, in the order they are documented.
var SpanRoles = []SpanRole{SpanRoleQuotation, SpanRoleLegal, SpanRoleProductName, SpanRoleCitation, SpanRoleCode}

// ValidSpanRole reports whether r is one of SpanRoles.
func ValidSpanRole(r SpanRole) bool {
	return slices.Contains(SpanRoles, r)
}

// SpanFact is one span fact on a block's source: where it sits, and the
// language or the role it records. Exactly one of Language and Role is set.
type SpanFact struct {
	Range    Anchor
	Language string
	Role     SpanRole
}

// Text is the source text the fact covers, the words a reader sees, with
// inline codes left out.
func (f SpanFact) Text(runs []Run) string {
	return RunsText(f.Range.ExtractRuns(runs))
}

// MarkSpanLanguage records that the source runs in r are written in lang. An
// empty tag or an empty range records nothing.
func (b *Block) MarkSpanLanguage(r Anchor, lang string) {
	lang = strings.TrimSpace(lang)
	if lang == "" || r.IsEmpty() {
		return
	}
	b.AddOverlaySpan(OverlayLanguage, Span{Range: r, Props: map[string]string{SpanPropLanguage: lang}})
}

// MarkSpanRole records the role the source runs in r play. An empty range
// records nothing.
func (b *Block) MarkSpanRole(r Anchor, role SpanRole) {
	if role == "" || r.IsEmpty() {
		return
	}
	b.AddOverlaySpan(OverlayRole, Span{Range: r, Props: map[string]string{SpanPropRole: string(role)}})
}

// SpanFacts lists the span facts on the block's source, the language spans
// first and then the role spans, each in the order it was recorded. A span
// whose range no longer fits the source runs is left out.
func (b *Block) SpanFacts() []SpanFact {
	var language, role []Span
	if o := b.OverlayOf(OverlayLanguage); o != nil {
		language = o.Spans
	}
	if o := b.OverlayOf(OverlayRole); o != nil {
		role = o.Spans
	}
	return SpanFactsFrom(b.SourceRuns(), language, role)
}

// SpanFactsFrom reads span facts from a language overlay's spans and a role
// overlay's spans over runs, for a caller that holds a view of the block
// rather than the block. A span whose range does not fit runs is left out.
func SpanFactsFrom(runs []Run, language, role []Span) []SpanFact {
	var out []SpanFact
	for _, s := range language {
		if lang := s.Props[SpanPropLanguage]; lang != "" && s.Range.InBounds(runs) {
			out = append(out, SpanFact{Range: s.Range, Language: lang})
		}
	}
	for _, s := range role {
		if r := s.Props[SpanPropRole]; r != "" && s.Range.InBounds(runs) {
			out = append(out, SpanFact{Range: s.Range, Role: SpanRole(r)})
		}
	}
	return out
}

// PairedCodeSpans finds each paired code at the top level of runs and the
// range of runs between its opening and closing halves, for a reader that
// records span facts from the inline markup it read. An opening half with no
// closing half at the same level is skipped.
func PairedCodeSpans(runs []Run, visit func(open *PcOpenRun, inner Anchor)) {
	for i, r := range runs {
		if r.PcOpen == nil {
			continue
		}
		for j := i + 1; j < len(runs); j++ {
			if c := runs[j].PcClose; c != nil && c.ID == r.PcOpen.ID {
				visit(r.PcOpen, SpanAnchor(RunPos{Run: i + 1}, RunPos{Run: j}))
				break
			}
		}
	}
}
