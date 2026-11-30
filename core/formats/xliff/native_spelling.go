package xliff

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
)

// A text node keeps the bytes it was read from (Text.Raw), and an element
// its tags (Spelling). An edit changes a unit's text, never how the document
// spelled the rest of it, so the writer writes what the edit left unchanged
// in its spelling as read: `&gt;` stays `&gt;` where XML would allow `>`,
// a CDATA section stays one, and `<xlf:g id='1'>` keeps its prefix and quotes.

// rawPiece is one unit of a text node's bytes and the text it reads as: a
// character, a reference, a comment or a line break.
type rawPiece struct {
	raw  string
	text string
	// section numbers, from 1, the CDATA section a character stands in; 0
	// for a piece outside any. A section's characters are pieces of their
	// own, so an edit inside a section keeps the rest of it.
	section int
}

// rawPieces splits raw character data into the pieces it reads as, in
// order, and reports false for bytes that are no character data: markup
// other than a CDATA section or a comment.
func rawPieces(raw string) ([]rawPiece, bool) {
	var out []rawPiece
	sections := 0
	for i := 0; i < len(raw); {
		rest := raw[i:]
		switch {
		case strings.HasPrefix(rest, "<![CDATA["):
			end := strings.Index(rest, "]]>")
			if end < 0 {
				return nil, false
			}
			body := rest[len("<![CDATA["):end]
			if body == "" {
				out = append(out, rawPiece{raw: rest[:end+3]})
			}
			sections++
			for j := 0; j < len(body); {
				p := charPiece(body[j:])
				p.section = sections
				out = append(out, p)
				j += len(p.raw)
			}
			i += end + 3
		case strings.HasPrefix(rest, "<!--"):
			end := strings.Index(rest, "-->")
			if end < 0 {
				return nil, false
			}
			out = append(out, rawPiece{raw: rest[:end+3]})
			i += end + 3
		case rest[0] == '<':
			return nil, false
		case rest[0] == '&':
			if p, ok := referencePiece(rest); ok {
				out = append(out, p)
				i += len(p.raw)
				continue
			}
			out = append(out, rawPiece{raw: "&", text: "&"})
			i++
		default:
			p := charPiece(rest)
			out = append(out, p)
			i += len(p.raw)
		}
	}
	return out, true
}

// charPiece reads the character at the start of s. XML reads a line break
// of either spelling as a line feed.
func charPiece(s string) rawPiece {
	switch {
	case strings.HasPrefix(s, "\r\n"):
		return rawPiece{raw: "\r\n", text: "\n"}
	case s[0] == '\r':
		return rawPiece{raw: "\r", text: "\n"}
	}
	_, n := utf8.DecodeRuneInString(s)
	return rawPiece{raw: s[:n], text: s[:n]}
}

// referencePiece reads the entity or character reference at the start of s.
func referencePiece(s string) (rawPiece, bool) {
	end := strings.IndexByte(s, ';')
	if end < 2 || end > 12 {
		return rawPiece{}, false
	}
	ref := s[:end+1]
	name := s[1:end]
	switch name {
	case "lt":
		return rawPiece{raw: ref, text: "<"}, true
	case "gt":
		return rawPiece{raw: ref, text: ">"}, true
	case "amp":
		return rawPiece{raw: ref, text: "&"}, true
	case "quot":
		return rawPiece{raw: ref, text: `"`}, true
	case "apos":
		return rawPiece{raw: ref, text: "'"}, true
	}
	if name[0] != '#' {
		return rawPiece{}, false
	}
	digits, base := name[1:], 10
	if strings.HasPrefix(digits, "x") {
		digits, base = digits[1:], 16
	}
	v, err := strconv.ParseUint(digits, base, 32)
	if err != nil || !utf8.ValidRune(rune(v)) {
		return rawPiece{}, false
	}
	return rawPiece{raw: ref, text: string(rune(v))}, true
}

// decodesTo reports whether raw reads as text, so it may stand for it.
func decodesTo(raw, text string) bool {
	pieces, ok := rawPieces(raw)
	if !ok {
		return false
	}
	var b strings.Builder
	for _, p := range pieces {
		b.WriteString(p.text)
	}
	return b.String() == text
}

// respell writes text, the content of a text node read as raw, keeping the
// spelling raw gives the start and the end of the text that text shares with
// it. What lies between is written into the CDATA section around it, or
// escaped as the writer escapes any text. With no raw spelling, the whole
// text is escaped.
func (o renderOpts) respell(t *Text, text string) string {
	if t == nil || t.Raw == "" || !o.KeepSpelling {
		return o.escapeText(text)
	}
	pieces, ok := rawPieces(t.Raw)
	if !ok {
		return o.escapeText(text)
	}
	// head counts the pieces that start text, and tail those that end it,
	// without the two overlapping.
	head, at := 0, 0
	for head < len(pieces) && strings.HasPrefix(text[at:], pieces[head].text) {
		at += len(pieces[head].text)
		head++
	}
	tail, back := 0, len(text)
	for tail < len(pieces)-head && strings.HasSuffix(text[at:back], pieces[len(pieces)-1-tail].text) {
		back -= len(pieces[len(pieces)-1-tail].text)
		tail++
	}
	w := spellingWriter{opts: o}
	for _, p := range pieces[:head] {
		w.piece(p)
	}
	next := 0
	if tail > 0 {
		next = pieces[len(pieces)-tail].section
	}
	w.changed(text[at:back], next)
	for _, p := range pieces[len(pieces)-tail:] {
		w.piece(p)
	}
	w.close()
	return w.b.String()
}

// spellingWriter writes the pieces of a text node as read, opening and
// closing the CDATA sections they stand in.
type spellingWriter struct {
	opts renderOpts
	b    strings.Builder
	// open is the CDATA section the writer is inside, 0 for none.
	open int
}

// piece writes p as read. A character the output charset cannot hold is
// written as a character reference, which a CDATA section cannot contain,
// so the section is closed before it.
func (w *spellingWriter) piece(p rawPiece) {
	enc := w.opts.EncodableAs
	if p.section > 0 && enc != nil && !encodable(enc, p.text) {
		w.close()
		w.b.WriteString(w.opts.escapeText(p.text))
		return
	}
	if p.section != w.open {
		w.close()
		if p.section > 0 {
			w.b.WriteString("<![CDATA[")
			w.open = p.section
		}
	}
	if p.section == 0 && enc != nil {
		w.b.WriteString(escapeUnencodableAsEntities(p.raw, enc))
		return
	}
	w.b.WriteString(p.raw)
}

// changed writes the text an edit changed. Inside a CDATA section, or just
// before one the text that follows stands in, it is written into the
// section, where it needs no escape; elsewhere it is escaped.
func (w *spellingWriter) changed(text string, next int) {
	if text == "" {
		return
	}
	section := w.open
	if section == 0 {
		section = next
	}
	enc := w.opts.EncodableAs
	if section > 0 && !strings.Contains(text, "]]>") && !strings.Contains(text, "\r") && (enc == nil || encodable(enc, text)) {
		if w.open == 0 {
			w.b.WriteString("<![CDATA[")
			w.open = section
		}
		w.b.WriteString(text)
		return
	}
	w.close()
	w.b.WriteString(w.opts.escapeText(text))
}

// close ends the CDATA section the writer is inside.
func (w *spellingWriter) close() {
	if w.open > 0 {
		w.b.WriteString("]]>")
		w.open = 0
	}
}

// encodable reports whether enc can hold every character of s.
func encodable(enc *encoding.Encoder, s string) bool {
	for _, r := range s {
		if !canEncode(enc, r) {
			return false
		}
	}
	return true
}

// tagName returns the qualified name a start tag as read gives an element,
// and local when there is none.
func tagName(open, local string) string {
	if !strings.HasPrefix(open, "<") {
		return local
	}
	name := open[1:]
	if end := strings.IndexAny(name, " \t\r\n/>"); end >= 0 {
		name = name[:end]
	}
	if name == "" {
		return local
	}
	return name
}

// writeElement writes an element with its tags as read when the writer keeps
// spelling, and rendered from its name and attributes otherwise. inner is the
// element's content. An element read self-closing is written so while it
// holds nothing; content an edit gave it is written between rendered tags.
func (o renderOpts) writeElement(b *strings.Builder, local string, attrs []Attr, tag Spelling, inner string) {
	if o.KeepSpelling && tag.Open != "" && (tag.Close != "" || inner == "") {
		b.WriteString(tag.Open)
		b.WriteString(inner)
		b.WriteString(tag.Close)
		return
	}
	name := o.name(local, tag)
	b.WriteString("<")
	b.WriteString(name)
	writeAttrs(b, attrs)
	b.WriteString(">")
	b.WriteString(inner)
	b.WriteString("</")
	b.WriteString(name)
	b.WriteString(">")
}

// writeEmptyElement writes an element that holds nothing: <x/>, <bx/>, <ex/>.
func (o renderOpts) writeEmptyElement(b *strings.Builder, local string, attrs []Attr, tag Spelling) {
	if o.KeepSpelling && tag.Open != "" {
		b.WriteString(tag.Open)
		b.WriteString(tag.Close)
		return
	}
	b.WriteString("<")
	b.WriteString(o.name(local, tag))
	writeAttrs(b, attrs)
	b.WriteString("/>")
}

// writeStartTag writes the start tag of an element whose end tag is written
// apart from it (writeEndTag), as content written from its runs places them.
// A tag read self-closing has no end tag to pair with, so both are rendered.
func (o renderOpts) writeStartTag(b *strings.Builder, local string, attrs []Attr, tag Spelling) {
	if o.KeepSpelling && tag.Open != "" && tag.Close != "" {
		b.WriteString(tag.Open)
		return
	}
	b.WriteString("<")
	b.WriteString(o.name(local, tag))
	writeAttrs(b, attrs)
	b.WriteString(">")
}

// writeEndTag writes the end tag writeStartTag paired with.
func (o renderOpts) writeEndTag(b *strings.Builder, local string, tag Spelling) {
	if o.KeepSpelling && tag.Open != "" && tag.Close != "" {
		b.WriteString(tag.Close)
		return
	}
	b.WriteString("</")
	b.WriteString(o.name(local, tag))
	b.WriteString(">")
}

// name is the name the writer renders an element's tags with: the qualified
// name it was read with while the writer keeps spelling, its local name
// otherwise.
func (o renderOpts) name(local string, tag Spelling) string {
	if o.KeepSpelling {
		return tagName(tag.Open, local)
	}
	return local
}
