package xcstrings

import (
	"fmt"
	"strings"
)

// encodeJSONString escapes a string the way Apple's JSONEncoder does for
// String Catalogs: forward slashes are NOT escaped, control characters use
// short escapes where defined and \uXXXX otherwise, and non-ASCII text is
// emitted as literal UTF-8 (Apple does not escape it). The result includes
// the surrounding double quotes.
func encodeJSONString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				b.WriteString(fmt.Sprintf(`\u%04x`, r))
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
