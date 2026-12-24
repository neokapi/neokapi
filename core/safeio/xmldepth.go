package safeio

import (
	"bytes"
	"io"
)

// XMLReader wraps r, an XML document in UTF-8, with the limits of b: a read fails
// past b.MaxBytes, as with [Budget.Reader], and at the first element nested
// deeper than b.MaxDepth, with a [LimitError] wrapping [ErrTooDeep]. name is the
// document, for the message. A parser over the reader can recurse, or repeat
// work for each level, without a guard of its own.
//
// The caller decodes first. In another charset "<" can be another byte, and the
// reader would count nothing. A caller that learns the charset from the document
// reads it with [Budget.Reader] and passes the text to [Budget.CheckXMLDepth].
//
// The reader counts tags and checks nothing else. In a document that leaves out
// end tags it counts deeper than the elements are, so HTML needs a count that
// follows the rules of HTML.
func (b Budget) XMLReader(r io.Reader, name string) io.Reader {
	return newXMLDepthReader(b.Reader(r), b.MaxDepth, name)
}

// CheckXMLDepth returns an error when the elements of content, an XML document in
// UTF-8, are nested deeper than b.MaxDepth. It counts as [Budget.XMLReader] does.
func (b Budget) CheckXMLDepth(content []byte, name string) error {
	if b.MaxDepth <= 0 {
		return nil
	}
	x := xmlDepthReader{max: b.MaxDepth, name: name}
	if x.scan(content); x.depth > x.max {
		return newLimitError(ErrTooDeep, int64(x.max), int64(x.depth), name)
	}
	return nil
}

// newXMLDepthReader bounds the elements nested in r to max. A max of 0 (or
// negative) disables the cap.
func newXMLDepthReader(r io.Reader, max int, name string) io.Reader {
	if max <= 0 {
		return r
	}
	return &xmlDepthReader{r: r, max: max, name: name}
}

// xmlDepthReader counts the elements open in the bytes that pass through it.
type xmlDepthReader struct {
	r          io.Reader
	name       string
	max, depth int
	err        error // sticky error once tripped

	in xmlPlace
	// tail holds the last bytes of the construct the reader is in, the newest
	// in the low byte.
	tail uint32
	// quote is the quote open in a start tag or a declaration, or 0.
	quote byte
	// nested counts the "<" open in a declaration. declared is set while a
	// comment inside one is read.
	nested   int
	declared bool
}

// xmlPlace is the construct a byte of an XML document is in.
type xmlPlace uint8

const (
	xmlText        xmlPlace = iota
	xmlOpen                 // after "<"
	xmlBang                 // after "<!"
	xmlStartTag             // in a start tag
	xmlEndTag               // in an end tag
	xmlInstruction          // in a processing instruction
	xmlComment              // in a comment
	xmlCDATA                // in a CDATA section
	xmlDeclaration          // in a document type declaration
)

// Read implements io.Reader.
func (x *xmlDepthReader) Read(p []byte) (int, error) {
	if x.err != nil {
		return 0, x.err
	}
	n, err := x.r.Read(p)
	if x.scan(p[:n]); x.depth > x.max {
		x.err = newLimitError(ErrTooDeep, int64(x.max), int64(x.depth), x.name)
		return 0, x.err
	}
	return n, err
}

// scan counts the tags in the next bytes of the document, up to the first one
// past the limit.
func (x *xmlDepthReader) scan(p []byte) {
	for i := 0; i < len(p) && x.depth <= x.max; i++ {
		// Long stretches with one possible end are skipped at once.
		if stop := x.skipTo(); stop != 0 {
			n := bytes.IndexByte(p[i:], stop)
			if n < 0 {
				return
			}
			i += n
		}
		x.step(p[i])
	}
}

// skipTo returns the only byte that can end the stretch the reader is in, or 0
// where more than one byte matters.
func (x *xmlDepthReader) skipTo() byte {
	switch {
	case x.quote != 0:
		return x.quote
	case x.in == xmlText:
		return '<'
	case x.in == xmlEndTag:
		return '>'
	}
	return 0
}

func (x *xmlDepthReader) enter(in xmlPlace) { x.in, x.tail = in, 0 }

// step takes the next byte of the document.
func (x *xmlDepthReader) step(c byte) {
	before := x.tail
	x.tail = before<<8 | uint32(c)
	switch x.in {
	case xmlText:
		x.enter(xmlOpen)
	case xmlOpen:
		switch c {
		case '/':
			x.enter(xmlEndTag)
		case '?':
			x.enter(xmlInstruction)
		case '!':
			x.enter(xmlBang)
		default:
			// Only a name starts a tag. Any other byte is a stray "<", or the
			// document is in another encoding.
			if c == '_' || c == ':' || c >= 0x80 || 'a' <= c|0x20 && c|0x20 <= 'z' {
				x.depth++
				x.enter(xmlStartTag)
				return
			}
			x.enter(xmlText)
		}
	case xmlBang:
		switch {
		case before == 0 && c == '-':
		case before == '-' && c == '-':
			x.enter(xmlComment)
		case before == 0 && c == '[':
			x.enter(xmlCDATA)
		default:
			x.nested = 0
			x.enter(xmlDeclaration)
		}
	case xmlStartTag:
		switch {
		case x.quoted(c) || c != '>':
		case before&0xff == '/':
			x.depth--
			x.enter(xmlText)
		default:
			x.enter(xmlText)
		}
	case xmlEndTag:
		if x.depth > 0 {
			x.depth--
		}
		x.enter(xmlText)
	case xmlInstruction:
		if c == '>' && before&0xff == '?' {
			x.enter(xmlText)
		}
	case xmlComment:
		switch {
		case c != '>' || before&0xffff != '-'<<8|'-':
		case x.declared:
			x.declared = false
			x.enter(xmlDeclaration)
		default:
			x.enter(xmlText)
		}
	case xmlCDATA:
		if c == '>' && before&0xffff == ']'<<8|']' {
			x.enter(xmlText)
		}
	case xmlDeclaration:
		switch {
		case x.quoted(c):
		case c == '-' && before&0xffffff == '<'<<16|'!'<<8|'-':
			x.nested--
			x.declared = true
			x.enter(xmlComment)
		case c == '<':
			x.nested++
		case c == '>' && x.nested == 0:
			x.enter(xmlText)
		case c == '>':
			x.nested--
		}
	}
}

// quoted reports whether c opens, closes or sits in a quoted value.
func (x *xmlDepthReader) quoted(c byte) bool {
	switch {
	case x.quote != 0:
		if c == x.quote {
			x.quote = 0
		}
		return true
	case c == '"' || c == '\'':
		x.quote = c
		return true
	}
	return false
}
