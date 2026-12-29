// Package spanmarkup records the span facts (model.SpanFact) that a format's
// markup declares. For the readers that carry inline HTML as codes, that is
// the language of an element with lang= or xml:lang=, and the role of a <q>, a
// <cite>, or a <code>, <kbd> or <samp>. For the readers of formats that set
// the language of text in styles, it is the language of each stretch of a
// block (MarkStretches).
//
// A tag is read with the golang.org/x/net/html tokenizer and never sliced by
// hand, so no input can push an offset out of range.
package spanmarkup

import (
	"regexp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"golang.org/x/net/html"
)

// roles are the inline elements whose words play a role a span rule can
// target.
var roles = map[string]model.SpanRole{
	"q":    model.SpanRoleQuotation,
	"cite": model.SpanRoleCitation,
	"code": model.SpanRoleCode,
	"kbd":  model.SpanRoleCode,
	"samp": model.SpanRoleCode,
}

// Tag is one HTML tag read from a code's raw markup.
type Tag struct {
	// Name is the element name, lower case.
	Name string
	// End reports a closing tag.
	End bool
	// SelfClosing reports a tag written `<x/>`, which wraps nothing.
	SelfClosing bool
	// Language is the language a start tag declares, xml:lang= over lang=.
	Language string
}

// Role is the role the tag's element gives its words, "" for none.
func (t Tag) Role() model.SpanRole { return RoleOf(t.Name) }

// RoleOf is the role the HTML element name gives its words, "" for none.
func RoleOf(name string) model.SpanRole { return roles[name] }

// languageTag is the form of a language tag, with "-" or "_" between subtags.
var languageTag = regexp.MustCompile(`^[A-Za-z]{1,8}(?:[-_][A-Za-z0-9]{1,8})*$`)

// Language returns value without surrounding white space if it has the form of
// a language tag, and "" for anything else, such as a template's variable.
func Language(value string) string {
	value = strings.TrimSpace(value)
	if !languageTag.MatchString(value) {
		return ""
	}
	return value
}

// ReadTag reads the one tag raw holds, such as `<span lang="fr">` or
// `</span>`. It reports false when raw does not begin with a start, end or
// self-closing tag.
func ReadTag(raw string) (Tag, bool) {
	z := html.NewTokenizer(strings.NewReader(raw))
	switch tt := z.Next(); tt {
	case html.StartTagToken, html.SelfClosingTagToken:
		tok := z.Token()
		return Tag{Name: strings.ToLower(tok.Data), SelfClosing: tt == html.SelfClosingTagToken, Language: languageOf(tok.Attr)}, true
	case html.EndTagToken:
		return Tag{Name: strings.ToLower(z.Token().Data), End: true}, true
	}
	return Tag{}, false
}

// languageOf reads xml:lang=, else lang=, from a start tag's attributes.
func languageOf(attrs []html.Attribute) string {
	lang := ""
	for _, a := range attrs {
		name := strings.ToLower(a.Key)
		if a.Namespace != "" {
			name = strings.ToLower(a.Namespace) + ":" + name
		}
		switch v := Language(a.Val); name {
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

// mark records what tag declares over inner.
func mark(b *model.Block, tag Tag, inner model.Anchor) {
	if tag.Language != "" {
		b.MarkSpanLanguage(inner, tag.Language)
	}
	if role := tag.Role(); role != "" {
		b.MarkSpanRole(inner, role)
	}
}

// Recorded reports whether a block already carries span facts, which a reader
// then leaves as they are.
func Recorded(b *model.Block) bool {
	return b.OverlayOf(model.OverlayLanguage) != nil || b.OverlayOf(model.OverlayRole) != nil
}

// MarkWrapping records the span facts of paired codes that wrap their words:
// the opening half holds the element's start tag and the closing half its end
// tag, as the HTML reader writes them. wraps picks the codes that hold HTML.
func MarkWrapping(b *model.Block, wraps func(*model.PcOpenRun) bool) {
	model.PairedCodeSpans(b.SourceRuns(), func(open *model.PcOpenRun, inner model.Anchor) {
		if !wraps(open) {
			return
		}
		if tag, ok := ReadTag(open.Data); ok && !tag.End && !tag.SelfClosing {
			mark(b, tag, inner)
		}
	})
}

// MarkSplit records the span facts of inline HTML whose start and end tags
// are codes of their own, as Markdown carries them: each tag is a code (a
// placeholder, or a paired code with nothing between its halves) and the words
// sit between the two. isTag picks the codes that hold one tag and returns its
// markup. A start tag pairs with the nearest following end tag of the same
// name at the same level; one with no end tag records nothing.
func MarkSplit(b *model.Block, isTag func(model.Run) (string, bool)) {
	runs := b.SourceRuns()
	type open struct {
		tag   Tag
		after int // the index of the first run after the start tag's code
	}
	var stack []open
	for i := 0; i < len(runs); i++ {
		raw, ok := isTag(runs[i])
		if !ok {
			continue
		}
		at := i
		// A paired code's closing half follows its opening half directly.
		if po := runs[i].PcOpen; po != nil && i+1 < len(runs) && runs[i+1].PcClose != nil && runs[i+1].PcClose.ID == po.ID {
			i++
		}
		tag, ok := ReadTag(raw)
		if !ok || tag.SelfClosing {
			continue
		}
		if !tag.End {
			stack = append(stack, open{tag: tag, after: i + 1})
			continue
		}
		for j, o := range slices.Backward(stack) {
			if o.tag.Name != tag.Name {
				continue
			}
			mark(b, o.tag, model.SpanAnchor(model.RunPos{Run: o.after}, model.RunPos{Run: at}))
			stack = stack[:j]
			break
		}
	}
}

// Stretch is the language that a document's styles set for the text runes
// [Start, End) of a block, "" for none.
type Stretch struct {
	Start, End int
	Language   string
}

// MarkStretches records a language span fact over each stretch whose language
// differs from the one the document is read as. Adjacent stretches in one
// language join into one span. Word processors write a language on nearly
// every run, usually the document's own language or a regional form of it, so
// only a different primary language is recorded. The stretches are in the order
// of the text.
func MarkStretches(b *model.Block, stretches []Stretch, document model.LocaleID) {
	own := primaryLanguage(string(document))
	var open Stretch
	at := model.NewRunCursor(b.SourceRuns())
	flush := func() {
		if open.End > open.Start {
			start := at.Position(open.Start)
			b.MarkSpanLanguage(model.SpanAnchor(start, at.Position(open.End)), open.Language)
		}
		open = Stretch{}
	}
	for _, st := range stretches {
		if st.Language == "" || primaryLanguage(st.Language) == own {
			flush()
			continue
		}
		if open.Language == st.Language && open.End == st.Start {
			open.End = st.End
			continue
		}
		flush()
		open = st
	}
	flush()
}

// primaryLanguage is a tag's language subtag, lower case: "fr" for "fr-CA".
func primaryLanguage(tag string) string {
	lang, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(tag)), "-")
	return lang
}
