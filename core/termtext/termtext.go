// Package termtext prepares text kapi did not write for a line of terminal
// output.
//
// A name, a reason or a message that came from a server, a plugin or a file
// can hold bytes that act on the terminal that prints them. An escape sequence
// moves the cursor, recolours or erases, which is enough to hide a line or to
// forge one. A line break starts a line of the text's own, and a bidirectional
// override shows characters in an order they are not stored in. Text of that
// kind goes through Plain or Quoted on its way to a person. A JSON record
// carries it as data and needs neither.
package termtext

import (
	"strconv"
	"strings"
	"unicode"
)

// cut marks text that Plain shortened.
const cut = "…"

// Plain returns s as text that stays inside the line it is printed on. Every
// control character, escape and line break included, becomes a space. The
// characters that reorder displayed text are removed. Text longer than limit
// runes is cut there and marked; a limit of zero or less keeps all of it.
func Plain(s string, limit int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		if limit > 0 && n == limit {
			b.WriteString(cut)
			break
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) || r == unicode.ReplacementChar {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// Quoted is Plain(s, limit) in double quotes, with a quote or a backslash in
// it escaped, for a value a sentence sets apart from its own words.
func Quoted(s string, limit int) string {
	return strconv.Quote(Plain(s, limit))
}
