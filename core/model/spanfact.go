package model

import (
	"slices"
	"strings"
	"unicode/utf8"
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
	var out []SpanFact
	runs := b.SourceRuns()
	if o := b.OverlayOf(OverlayLanguage); o != nil {
		for _, s := range o.Spans {
			if lang := s.Props[SpanPropLanguage]; lang != "" && s.Range.InBounds(runs) {
				out = append(out, SpanFact{Range: s.Range, Language: lang})
			}
		}
	}
	if o := b.OverlayOf(OverlayRole); o != nil {
		for _, s := range o.Spans {
			if role := s.Props[SpanPropRole]; role != "" && s.Range.InBounds(runs) {
				out = append(out, SpanFact{Range: s.Range, Role: SpanRole(role)})
			}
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

// LanguageTagOfMarkup reads a lang or xml:lang attribute out of the raw
// opening tag of an inline element, such as `<span lang="fr">`. It answers ""
// when the tag carries none.
func LanguageTagOfMarkup(tag string) string {
	for _, name := range []string{"xml:lang", "lang"} {
		if v := markupAttr(tag, name); v != "" {
			return v
		}
	}
	return ""
}

// markupAttr reads one attribute's value out of a raw start tag, quoted with
// either quote or not at all. The name must stand as a whole attribute name:
// "lang" does not match inside "xml:lang" or "hreflang".
func markupAttr(tag, name string) string {
	lower := strings.ToLower(tag)
	for from := 0; ; {
		i := strings.Index(lower[from:], name)
		if i < 0 {
			return ""
		}
		i += from
		from = i + len(name)
		if i > 0 {
			prev, _ := utf8.DecodeLastRuneInString(lower[:i])
			if prev != ' ' && prev != '\t' && prev != '\n' && prev != '\r' {
				continue
			}
		}
		rest := strings.TrimLeft(tag[from:], " \t\r\n")
		if !strings.HasPrefix(rest, "=") {
			continue
		}
		rest = strings.TrimLeft(rest[1:], " \t\r\n")
		if rest == "" {
			return ""
		}
		if q := rest[0]; q == '"' || q == '\'' {
			if end := strings.IndexByte(rest[1:], q); end >= 0 {
				return strings.TrimSpace(rest[1 : 1+end])
			}
			return ""
		}
		end := strings.IndexAny(rest, " \t\r\n/>")
		if end < 0 {
			end = len(rest)
		}
		return strings.TrimSpace(rest[:end])
	}
}
