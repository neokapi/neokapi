package skills

import (
	"bytes"
	"fmt"
	"regexp"
)

// The mark kapi writes at the end of a skill file it puts into a project: the
// version of kapi, and a digest of the text above it. A file whose digest
// matches is kapi's own, and a later version may replace it. A file whose
// digest does not match was changed since kapi wrote it.
//
// The mark is an HTML comment on the last line, so the front matter and the
// text of the skill are as they ship.

// markPattern matches the mark as the last thing in a file.
var markPattern = regexp.MustCompile(`\s*<!-- kapi:owned (\S+) sha256:([0-9a-f]+) -->\s*$`)

// markDigits is how much of the digest the mark has. An assistant loads the
// mark with the skill, so it stays short.
const markDigits = 16

// Stamp returns text as kapi writes it into a project, with the mark of the
// given version of kapi at its end.
func Stamp(text []byte, version string) []byte {
	text = trimText(normalize(text))
	return fmt.Appendf(bytes.Clone(text), "\n\n<!-- kapi:owned %s sha256:%s -->\n", version, digest(text)[:markDigits])
}

// Unstamp returns the text of a skill file without its mark and without the
// line breaks at its end, and the version of kapi that wrote it. owned is false
// for a file with no mark, and for one whose text is not what kapi wrote.
func Unstamp(body []byte) (text []byte, version string, owned bool) {
	body = normalize(body)
	m := markPattern.FindSubmatchIndex(body)
	if m == nil {
		return trimText(body), "", false
	}
	text = trimText(body[:m[0]])
	version = string(body[m[2]:m[3]])
	return text, version, string(body[m[4]:m[5]]) == digest(text)[:markDigits]
}

// SameText reports whether two skill files have the same text, whatever their
// marks and line endings.
func SameText(a, b []byte) bool {
	ta, _, _ := Unstamp(a)
	tb, _, _ := Unstamp(b)
	return bytes.Equal(ta, tb)
}

// normalize gives body the line endings kapi writes. Git on Windows can check a
// file out with others, which changes nothing in its text.
func normalize(body []byte) []byte {
	return bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n"))
}

// trimText drops the line breaks at the end of a text.
func trimText(text []byte) []byte { return bytes.TrimRight(text, "\n") }
