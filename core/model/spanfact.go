package model

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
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
	type pair struct{ open, end int }
	var pairs []pair
	// closing is where the next closing half of each id is, from the end back.
	closing := map[string]int{}
	for i, r := range slices.Backward(runs) {
		if r.PcClose != nil {
			closing[r.PcClose.ID] = i
		} else if r.PcOpen != nil {
			if end, ok := closing[r.PcOpen.ID]; ok {
				pairs = append(pairs, pair{i, end})
			}
		}
	}
	for _, p := range slices.Backward(pairs) {
		visit(runs[p.open].PcOpen, SpanAnchor(RunPos{Run: p.open + 1}, RunPos{Run: p.end}))
	}
}

// TargetSpanFacts lists the span facts on the translation in loc: the
// language and role overlays filed under the locale's edition, read the way
// SpanFacts reads the source's. The translation filed under no language
// carries none.
func (b *Block) TargetSpanFacts(loc LocaleID) []SpanFact {
	key := Variant(loc)
	if key.IsZero() {
		return nil
	}
	var language, role []Span
	if o := b.editionOverlay(OverlayLanguage, key); o != nil {
		language = o.Spans
	}
	if o := b.editionOverlay(OverlayRole, key); o != nil {
		role = o.Spans
	}
	return SpanFactsFrom(b.TargetRuns(loc), language, role)
}

// onlyWordMatch returns the byte offset of the one place words appear in
// text as words of their own: a match whose edge sits inside a longer word
// ("Pro" in "Products") does not count. It reports false when there is no
// such place or more than one.
func onlyWordMatch(text, words string) (int, bool) {
	if words == "" {
		return 0, false
	}
	found := -1
	for from := 0; from <= len(text)-len(words); {
		i := strings.Index(text[from:], words)
		if i < 0 {
			break
		}
		at := from + i
		before, _ := utf8.DecodeLastRuneInString(text[:at])
		after, _ := utf8.DecodeRuneInString(text[at+len(words):])
		first, _ := utf8.DecodeRuneInString(words)
		last, _ := utf8.DecodeLastRuneInString(words)
		if !(isWordRune(first) && isWordRune(before)) && !(isWordRune(last) && isWordRune(after)) {
			if found >= 0 {
				return 0, false
			}
			found = at
		}
		_, size := utf8.DecodeRuneInString(text[at:])
		from = at + size
	}
	return found, found >= 0
}

func isWordRune(r rune) bool {
	return r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

// AlignedSpanFact is a source span fact and where it sits in a translation.
type AlignedSpanFact struct {
	Source SpanFact
	// Target is the range in the translation's runs, which covers the words
	// the source span's words became.
	Target Anchor
}

// AlignSpanFacts locates each source span fact in the translation in loc.
//
// A fact whose range is exactly the inside of a paired code is found inside
// the translation's paired code of the same id, wherever the translation moved
// it and whatever words it now holds. Any other fact is found where its words
// appear in the translation as the source writes them, as words of their own,
// when they appear so exactly once. A fact found neither way is left out: a translation that
// rewrote the words of a span outside any code gives no position to record.
func (b *Block) AlignSpanFacts(loc LocaleID) []AlignedSpanFact {
	if !b.HasTarget(loc) {
		return nil
	}
	source, target := b.SourceRuns(), b.TargetRuns(loc)
	inner := map[[2]RunPos]string{}
	PairedCodeSpans(source, func(open *PcOpenRun, a Anchor) { inner[[2]RunPos{a.Start, a.End}] = open.ID })
	targetInner := map[string]Anchor{}
	PairedCodeSpans(target, func(open *PcOpenRun, a Anchor) {
		if _, dup := targetInner[open.ID]; !dup {
			targetInner[open.ID] = a
		}
	})
	flat := RunsText(target)
	var out []AlignedSpanFact
	for _, f := range b.SpanFacts() {
		if len(f.Range.Path) == 0 {
			if id, ok := inner[[2]RunPos{f.Range.Start, f.Range.End}]; ok {
				if at, ok := targetInner[id]; ok {
					out = append(out, AlignedSpanFact{Source: f, Target: at})
					continue
				}
			}
		}
		start, ok := onlyWordMatch(flat, f.Text(source))
		if !ok {
			continue
		}
		out = append(out, AlignedSpanFact{Source: f, Target: RangeAnchorForBytes(target, start, start+len(f.Text(source)))})
	}
	return out
}

// CarriedSpanFacts is what CarrySpanFacts records on the translation in loc:
// the spans of its language overlay and of its role overlay. Each carries the
// source range it came from under SpanPropSource, so a reader can pair the
// two.
func (b *Block) CarriedSpanFacts(loc LocaleID) (language, role []Span) {
	for _, a := range b.AlignSpanFacts(loc) {
		r := a.Source.Range
		props := map[string]string{SpanPropSource: fmt.Sprintf("%d:%d-%d:%d", r.Start.Run, r.Start.Offset, r.End.Run, r.End.Offset)}
		if a.Source.Language != "" {
			props[SpanPropLanguage] = a.Source.Language
			language = append(language, Span{Range: a.Target, Props: props})
		} else {
			props[SpanPropRole] = string(a.Source.Role)
			role = append(role, Span{Range: a.Target, Props: props})
		}
	}
	return language, role
}

// CarrySpanFacts records on the translation in loc the span facts
// AlignSpanFacts locates there, replacing any the translation carried, and
// reports how many it recorded. A caller that writes through a tool view
// writes CarriedSpanFacts with the view's SetOverlay instead.
func (b *Block) CarrySpanFacts(loc LocaleID) int {
	key := Variant(loc)
	if key.IsZero() {
		return 0
	}
	language, role := b.CarriedSpanFacts(loc)
	b.removeEditionOverlay(OverlayLanguage, key)
	b.removeEditionOverlay(OverlayRole, key)
	if len(language) > 0 {
		b.Overlays = append(b.Overlays, Overlay{Type: OverlayLanguage, Edition: key, Spans: language})
	}
	if len(role) > 0 {
		b.Overlays = append(b.Overlays, Overlay{Type: OverlayRole, Edition: key, Spans: role})
	}
	return len(language) + len(role)
}

// SpanPropSource is the property a span fact carried to a translation records
// its source range under, as run:offset-run:offset.
const SpanPropSource = "source"

// editionOverlay returns the overlay of type t filed under key, or nil.
func (b *Block) editionOverlay(t OverlayType, key EditionKey) *Overlay {
	for i := range b.Overlays {
		if b.Overlays[i].Type == t && b.Overlays[i].Edition == key {
			return &b.Overlays[i]
		}
	}
	return nil
}

// removeEditionOverlay drops every overlay of type t filed under key.
func (b *Block) removeEditionOverlay(t OverlayType, key EditionKey) {
	b.Overlays = slices.DeleteFunc(b.Overlays, func(o Overlay) bool { return o.Type == t && o.Edition == key })
}
