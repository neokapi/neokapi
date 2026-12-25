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
	"path/filepath"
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
		if hidden(r) {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// hidden reports a character that acts on the line it is printed on: a control
// character, a line or paragraph separator, one that reorders the text, or
// bytes that are no text.
func hidden(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control, unicode.Zl, unicode.Zp) || r == unicode.ReplacementChar
}

// Quoted is Plain(s, limit) in double quotes, with a quote or a backslash in
// it escaped, for a value a sentence sets apart from its own words.
func Quoted(s string, limit int) string {
	return strconv.Quote(Plain(s, limit))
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
		if r != ' ' && !strconv.IsPrint(r) {
			return false
		}
	}
	return true
}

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
	return escaped(msg)
}

// escaped returns s with each line break as a space and every other
// character that does not print as a Go escape, without the quotes Path adds.
func escaped(s string) string {
	if printable(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r == '\n' || r == '\r':
			b.WriteByte(' ')
		case r == ' ' || strconv.IsPrint(r):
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

// ShellArg is s as one argument of a command a person copies into bash or zsh,
// quoted when it holds anything but letters, digits and . / _ - : @. A document
// inside a KPZ holds a "!", which an interactive shell expands. On Windows a
// backslash stays bare too, so that a path works in every shell there.
//
// Text with a character Plain takes out is written in the $'…' form, each of
// those characters as the bytes it is made of: an escape as \x1b, a
// bidirectional override as \xe2\x80\xae. The argument then prints as one line
// and still names the same thing.
func ShellArg(s string) string {
	if strings.ContainsFunc(s, hidden) {
		return shellEscaped(s)
	}
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("./_-:@", r) || r == filepath.Separator)
	}) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellEscaped is s in the $'…' form. The bash of macOS reads no \u there, so
// every escape is a byte. A quote is one too: the history expansion of a shell
// takes \' for the end of the text.
func shellEscaped(s string) string {
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if part := s[i : i+size]; hidden(r) || r == '\'' || r == '\\' {
			for _, c := range []byte(part) {
				fmt.Fprintf(&b, `\x%02x`, c)
			}
		} else {
			b.WriteString(part)
		}
		i += size
	}
	b.WriteByte('\'')
	return b.String()
}
