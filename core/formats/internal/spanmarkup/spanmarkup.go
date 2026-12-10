// Package spanmarkup records the span facts (model.SpanFact) that inline HTML
// markup declares, for the readers that carry inline HTML as codes: the
// language of an element with lang= or xml:lang=, and the role of a <q>, a
// <cite>, or a <code>, <kbd> or <samp>.
//
// A tag is read with the golang.org/x/net/html tokenizer and never sliced by
// hand, so no input can push an offset out of range.
package spanmarkup

import (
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
func (t Tag) Role() model.SpanRole { return roles[t.Name] }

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
