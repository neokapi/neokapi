package format

import (
	"bytes"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/xmlesc"
)

// SetXMLLanguage returns tag, the bytes of one start tag, with the attribute
// name naming the language locale, in the quotes it has. ok is false, and tag
// is as it was, when the tag has no such attribute.
func SetXMLLanguage(tag []byte, name string, locale model.LocaleID) (out []byte, ok bool) {
	start, end, ok := xmlAttrValue(tag, name)
	if !ok {
		return tag, false
	}
	out = make([]byte, 0, len(tag)+len(locale))
	out = append(out, tag[:start]...)
	value := xmlesc.Attr(string(locale))
	if tag[start-1] == '\'' {
		// Attr escapes for a value in double quotes.
		value = strings.ReplaceAll(value, "'", "&apos;")
	}
	out = append(out, value...)
	return append(out, tag[end:]...), true
}

// xmlAttrValue finds the value of the attribute name in the start tag tag, as
// the bytes between its quotes. A name in another attribute's value does not
// count.
func xmlAttrValue(tag []byte, name string) (start, end int, ok bool) {
	i := 0
	for i < len(tag) && !isXMLSpace(tag[i]) {
		i++
	}
	for i < len(tag) {
		for i < len(tag) && isXMLSpace(tag[i]) {
			i++
		}
		nameStart := i
		for i < len(tag) && tag[i] != '=' && tag[i] != '>' && !isXMLSpace(tag[i]) {
			i++
		}
		found := string(tag[nameStart:i]) == name
		for i < len(tag) && isXMLSpace(tag[i]) {
			i++
		}
		if i >= len(tag) || tag[i] != '=' {
			if i < len(tag) && tag[i] == '>' {
				return 0, 0, false
			}
			continue
		}
		i++
		for i < len(tag) && isXMLSpace(tag[i]) {
			i++
		}
		if i >= len(tag) || (tag[i] != '"' && tag[i] != '\'') {
			continue
		}
		quote := tag[i]
		i++
		size := bytes.IndexByte(tag[i:], quote)
		if size < 0 {
			return 0, 0, false
		}
		if found {
			return i, i + size, true
		}
		i += size + 1
	}
	return 0, 0, false
}

// HasXMLAttr reports whether tag, the bytes of one start tag, has the attribute
// name.
func HasXMLAttr(tag []byte, name string) bool {
	_, _, ok := xmlAttrValue(tag, name)
	return ok
}

func isXMLSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }

// XMLRootTag finds the start tag of the root element in the head of an XML
// document. ok is false when head ends before the tag does.
func XMLRootTag(head []byte) (start, end int, ok bool) {
	i := 0
	for {
		next := bytes.IndexByte(head[i:], '<')
		if next < 0 {
			return 0, 0, false
		}
		i += next
		n := XMLMarkupLen(head[i:])
		if n < 0 {
			return 0, 0, false
		}
		if head[i+1] != '!' && head[i+1] != '?' {
			return i, i + n, true
		}
		i += n
	}
}

// XMLMarkupLen is the length of the tag, comment, CDATA section, processing
// instruction or declaration at the start of b, or -1 when b ends before it. A
// '>' in quotes, or in a DOCTYPE's internal subset, does not end it.
func XMLMarkupLen(b []byte) int {
	for _, m := range [][2]string{{"<!--", "-->"}, {"<![CDATA[", "]]>"}, {"<?", "?>"}} {
		if bytes.HasPrefix(b, []byte(m[0])) {
			n := bytes.Index(b, []byte(m[1]))
			if n < 0 {
				return -1
			}
			return n + len(m[1])
		}
	}
	var quote byte
	depth := 0
	for i, c := range b {
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[':
			depth++
		case c == ']':
			depth--
		case c == '>' && depth <= 0:
			return i + 1
		}
	}
	return -1
}
