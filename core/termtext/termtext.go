// Package termtext prepares text kapi did not write for a line of terminal
// output.
//
// A name, a reason or a message that came from a server, a plugin or a file
// can hold bytes that act on the terminal that prints them. An escape sequence
// moves the cursor, recolours or erases, which is enough to hide a line or to
// forge one. A line break starts a line of the text's own, and a bidirectional
// override shows characters in an order they are not stored in. Text of that
// kind goes through Plain or Quoted on its way to a person, a file's path
// through Path, an error through Error, and text a person is asked to accept
// through Shown. A JSON record carries it as data and needs none of them.
package termtext

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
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

// Shown returns s with each character a reader would not see written as a Go
// escape: a control character as \x1b, a line break as \n, a bidirectional
// override as \u202e, a zero-width space as \u200b. It is for text a person
// reads before they accept it, which has to look like what it says, so it cuts
// and removes nothing. Every space stays as it is, and so do the two joiners
// that Persian, Indic scripts and emoji are written with.
func Shown(s string) string {
	return escaped(s, func(r rune) bool {
		return printsOnLine(r) || unicode.Is(unicode.Zs, r) || r == '\u200c' || r == '\u200d'
	})
}

// Path returns p as it is when every character in it prints, and otherwise in
// double quotes with each character that does not print written as a Go
// escape: a line break as \n, an escape as \x1b, a bidirectional override as
// \u202e. A project can name a file with any of these, so a path goes through
// Path before it reaches a line of terminal output. Unlike Plain, Path keeps
// every character, so the name it prints is the file's own.
func Path(p string) string {
	if printable(p) {
		return p
	}
	return strconv.Quote(p)
}

// printable reports whether s is valid UTF-8 with no character that fails
// strconv.IsPrint, a space aside.
func printable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !printsOnLine(r) {
			return false
		}
	}
	return true
}

func printsOnLine(r rune) bool { return r == ' ' || strconv.IsPrint(r) }

// Error returns err's message as one line of text for a terminal. Each path
// an operating-system error in err's chain names (an *fs.PathError or an
// *os.LinkError) is written as Path writes it, wherever the message holds it,
// so a message that names the same path in its own words is covered too.
//
// A line break kapi wrote cannot be told from one that came in with a file
// name or a server's message, so every line break becomes a space: text from
// outside cannot start a line of its own. Every other character that does not
// print is written as a Go escape (\x1b, \a, \u202e), as Path writes it. The
// error value itself is unchanged, for errors.Is and for a JSON record.
func Error(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	paths := osErrorPaths(err)
	// The longest first, so a path is not rewritten inside a longer one.
	slices.SortFunc(paths, func(a, b string) int { return len(b) - len(a) })
	for _, p := range paths {
		msg = strings.ReplaceAll(msg, p, Path(p))
	}
	return escaped(strings.NewReplacer("\n", " ", "\r", " ").Replace(msg), printsOnLine)
}

// escaped returns s with every character that keep refuses as a Go escape,
// without the quotes Path adds.
func escaped(s string, keep func(rune) bool) string {
	if printable(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case keep(r):
			b.WriteRune(r)
		default:
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		}
		i += size
	}
	return b.String()
}

// osErrorPaths returns the paths the operating-system errors in err's chain
// name that Path would quote.
func osErrorPaths(err error) []string {
	var paths []string
	add := func(p string) {
		if p != "" && !printable(p) && !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	var walk func(error)
	walk = func(e error) {
		for e != nil {
			// The first of each kind at or below e: walking every link of
			// the chain reaches each one as the first below itself.
			if pe, ok := errors.AsType[*fs.PathError](e); ok {
				add(pe.Path)
			}
			if le, ok := errors.AsType[*os.LinkError](e); ok {
				add(le.Old)
				add(le.New)
			}
			if multi, ok := e.(interface{ Unwrap() []error }); ok {
				for _, inner := range multi.Unwrap() {
					walk(inner)
				}
				return
			}
			e = errors.Unwrap(e)
		}
	}
	walk(err)
	return paths
}
