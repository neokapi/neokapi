package xliff

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/ianaindex"
)

// isUTF8 reports whether name is empty or names UTF-8.
func isUTF8(name string) bool {
	n := strings.ReplaceAll(strings.ToLower(name), "-", "")
	return n == "" || n == "utf8"
}

// sameCharset reports whether a and b name the same charset, under any of
// its IANA names (latin1 and ISO-8859-1 are one).
func sameCharset(a, b string) bool {
	if isUTF8(a) || isUTF8(b) {
		return isUTF8(a) == isUTF8(b)
	}
	if strings.EqualFold(a, b) {
		return true
	}
	ea, errA := ianaindex.IANA.Encoding(a)
	eb, errB := ianaindex.IANA.Encoding(b)
	if errA != nil || errB != nil || ea == nil || eb == nil {
		return false
	}
	na, errA := ianaindex.IANA.Name(ea)
	nb, errB := ianaindex.IANA.Name(eb)
	return errA == nil && errB == nil && na == nb
}

// withDeclaredEncoding makes the XML declaration at the head of doc name
// charset: its encoding attribute is set, or added after the version. A
// document with no declaration gets one only for a charset other than
// UTF-8, which is the charset XML assumes without one.
func withDeclaredEncoding(doc []byte, charset string) []byte {
	var bom []byte
	body := doc
	if bytes.HasPrefix(body, []byte("\xEF\xBB\xBF")) {
		bom, body = body[:3], body[3:]
	}
	if !bytes.HasPrefix(body, []byte("<?xml")) {
		if isUTF8(charset) {
			return doc
		}
		decl := `<?xml version="1.0" encoding="` + charset + `"?>` + "\n"
		return slices.Concat(bom, []byte(decl), body)
	}
	end := bytes.Index(body, []byte("?>"))
	if end < 0 {
		return doc
	}
	decl := string(body[:end])
	if at := strings.Index(decl, "encoding"); at >= 0 {
		rest := strings.TrimLeft(decl[at+len("encoding"):], " \t\r\n=")
		if rest != "" && (rest[0] == '"' || rest[0] == '\'') {
			if q := strings.IndexByte(rest[1:], rest[0]); q >= 0 {
				valueStart := len(decl) - len(rest) + 1
				decl = decl[:valueStart] + charset + decl[valueStart+q:]
				return slices.Concat(bom, []byte(decl), body[end:])
			}
		}
		return doc
	}
	// No encoding attribute: it follows the version (XML 1.0, section 2.8).
	at := strings.Index(decl, "version")
	if at < 0 {
		return doc
	}
	rest := strings.TrimLeft(decl[at+len("version"):], " \t\r\n=")
	if rest == "" || (rest[0] != '"' && rest[0] != '\'') {
		return doc
	}
	q := strings.IndexByte(rest[1:], rest[0])
	if q < 0 {
		return doc
	}
	after := len(decl) - len(rest) + q + 2
	decl = decl[:after] + ` encoding="` + charset + `"` + decl[after:]
	return slices.Concat(bom, []byte(decl), body[end:])
}

// encodeIn encodes the UTF-8 document doc in charset. A character the
// charset cannot hold is refused by name: the writer writes a character
// reference for one in any text it renders, so one that remains stands
// where XML allows no reference.
func encodeIn(doc []byte, charset string) ([]byte, error) {
	enc := encoderForCharset(charset)
	if enc == nil {
		return nil, fmt.Errorf("xliff writer: no encoder for the document's charset %q", charset)
	}
	out, err := enc.Bytes(doc)
	if err == nil {
		return out, nil
	}
	for i := 0; i < len(doc); {
		r, n := utf8.DecodeRune(doc[i:])
		if !canEncode(enc, r) {
			return nil, fmt.Errorf("xliff writer: the document declares %s, which cannot encode %U %q at byte %d of its UTF-8 form, and a character reference is not allowed there", charset, r, r, i)
		}
		i += n
	}
	return nil, fmt.Errorf("xliff writer: encode in %s: %w", charset, err)
}
