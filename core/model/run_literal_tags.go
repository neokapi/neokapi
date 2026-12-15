package model

import (
	"regexp"
	"strings"
)

// Text can hold the tag syntax the model text uses for inline codes, as prose:
// documentation of that syntax writes `<x id="1"/>` in a code span. Read back
// unchanged, such a literal would parse as a code. EscapeLiteralTags rewrites
// the text so no literal can be read as a tag, and UnescapeLiteralTags turns
// it back.
//
// A tag begins with "<x" and a whitespace character (runPlaceholderTagRe), so
// only that opening is escaped, as "&lt;x", the spelling markup gives a
// literal "<". Text that already holds such an escape ("&lt;x ", "&amp;lt;x ",
// and so on) gains one "amp;", so every escaped form reads back to exactly the
// text it came from. Text without "<x" before whitespace, and without an
// escape of one, is left as it is.

// literalTagRe matches a literal tag opening, or one escaped any number of
// times.
var literalTagRe = regexp.MustCompile(`(?:<|&(?:amp;)*lt;)x\s`)

// escapedTagRe matches an escaped tag opening.
var escapedTagRe = regexp.MustCompile(`&(?:amp;)*lt;x\s`)

// EscapeLiteralTags returns text with each "<x" before whitespace written as
// "&lt;x", and each escape of one given one more "amp;". The result holds no
// substring the tag syntax reads as a tag.
func EscapeLiteralTags(text string) string {
	if !strings.Contains(text, "x") || !strings.ContainsAny(text, "<&") {
		return text
	}
	return literalTagRe.ReplaceAllStringFunc(text, func(m string) string {
		if m[0] == '<' {
			return "&lt;" + m[1:]
		}
		return "&amp;" + m[1:]
	})
}

// UnescapeLiteralTags is the inverse of EscapeLiteralTags.
func UnescapeLiteralTags(text string) string {
	if !strings.Contains(text, "&") {
		return text
	}
	return escapedTagRe.ReplaceAllStringFunc(text, func(m string) string {
		if strings.HasPrefix(m, "&lt;") {
			return "<" + m[len("&lt;"):]
		}
		return "&" + m[len("&amp;"):]
	})
}

// taggedText builds tagged text: the text between two tags escaped as a whole,
// so a literal split across runs is escaped too, and each tag as it is.
type taggedText struct {
	out, text strings.Builder
}

func (t *taggedText) addText(s string) { t.text.WriteString(s) }

func (t *taggedText) addTag(s string) {
	t.flush()
	t.out.WriteString(s)
}

func (t *taggedText) flush() {
	if t.text.Len() == 0 {
		return
	}
	t.out.WriteString(EscapeLiteralTags(t.text.String()))
	t.text.Reset()
}

func (t *taggedText) String() string {
	t.flush()
	return t.out.String()
}

// appendTagged writes runs to t, each inline code as its placeholder tag and a
// plural or select as its branch (pluralBranch, selectBranch). With charRefs,
// a placeholder that stands for characters (CharacterReference) is written as
// those characters, as text.
func appendTagged(t *taggedText, runs []Run, charRefs bool) {
	for _, r := range runs {
		switch {
		case r.Text != nil:
			t.addText(r.Text.Text)
		case r.Plural != nil:
			appendTagged(t, pluralBranch(r.Plural), charRefs)
		case r.Select != nil:
			appendTagged(t, selectBranch(r.Select), charRefs)
		default:
			if chars, ok := CharacterReference(r.Ph); charRefs && ok {
				t.addText(chars)
				continue
			}
			var tag strings.Builder
			appendRunsPlaceholder(&tag, []Run{r})
			t.addTag(tag.String())
		}
	}
}
