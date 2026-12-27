package tools

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/pseudo"
)

// Program syntax that check.PlaceholderText leaves in a text, because a term
// may stand in it: a printf conversion with its flags and width, a tag, and a
// character reference such as &nbsp;.
var keptSyntax = []*regexp.Regexp{
	regexp.MustCompile(pseudo.PrintfPattern),
	regexp.MustCompile(pseudo.MarkupPattern),
	regexp.MustCompile(`&(?:[A-Za-z][A-Za-z0-9]*|#[0-9]+|#[xX][0-9A-Fa-f]+);`),
}

// keptRunes reports, for each rune of ts.text, whether a program reads it
// rather than a person, so a change of the letters has to leave it as it is.
// It is nil when the text holds no such rune. These are the runs marked
// no-translate, and what a format reader left inside a text run: placeholders,
// the syntax of a plural or select, URLs, inline code and keptSyntax.
func (ts textSeq) keptRunes() []bool {
	text := string(ts.text)
	if len(ts.noTranslate) == 0 && !strings.ContainsAny(text, "{$%<&`/.") {
		return nil
	}
	bytes := make([]bool, len(text))
	for i, masked := 0, check.PlaceholderText(text); i < len(text); i++ {
		bytes[i] = masked[i] != text[i]
	}
	spans := check.CodeSpans(text)
	for _, re := range keptSyntax {
		for _, m := range re.FindAllStringIndex(text, -1) {
			spans = append(spans, [2]int{m[0], m[1]})
		}
	}
	for _, sp := range spans {
		for i := sp[0]; i < sp[1]; i++ {
			bytes[i] = true
		}
	}
	runes := make([]bool, len(ts.text))
	at := 0
	for i, r := range ts.text {
		runes[i] = bytes[at]
		at += utf8.RuneLen(r)
	}
	for _, sp := range ts.noTranslate {
		for i := sp[0]; i < sp[1]; i++ {
			runes[i] = true
		}
	}
	return runes
}
