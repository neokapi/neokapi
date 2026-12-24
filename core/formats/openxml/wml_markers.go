// The comments the reader and the writer put into the markup of a
// WordprocessingML part as markers: the place of a block in a drawing, a
// paragraph to put back, an empty element to keep. A comment of the file can
// have the same text, so a part is read with such a comment changed, and
// written with it changed back.

package openxml

import "bytes"

const (
	// fileCommentMark follows the start of a comment of the file whose own
	// text starts the way a marker's does.
	fileCommentMark = "KAPI-FILE:"
	cdataOpen       = "<![CDATA["
	cdataClose      = "]]>"
)

// ownMarkerStarts are the first characters inside the comments this package
// writes.
var ownMarkerStarts = []string{"KAPI-", "kapi-"}

// hideFileMarkers changes each comment of a part that starts the way a marker
// does, so that nothing takes it for one. The same characters in a processing
// instruction get the same mark. In a CDATA section, where a mark would become
// text, the section is split between them instead. The part says what it said
// before, and showFileMarkers gives its bytes back.
func hideFileMarkers(part []byte) []byte {
	if !holdsMarkerStart(part) {
		return part
	}
	var out []byte
	for len(part) > 0 {
		n, cdata := cdataStretch(part)
		mark := fileCommentMark
		if cdata {
			mark = cdataClose + cdataOpen
		}
		out = append(out, replaceMarkerStarts(part[:n], "", mark)...)
		part = part[n:]
	}
	return out
}

// showFileMarkers undoes hideFileMarkers.
func showFileMarkers(part []byte) []byte {
	if !bytes.Contains(part, []byte("<!--"+fileCommentMark)) && !bytes.Contains(part, []byte("<!--"+cdataClose+cdataOpen)) {
		return part
	}
	part = replaceMarkerStarts(part, cdataClose+cdataOpen, "")
	return replaceMarkerStarts(part, fileCommentMark, "")
}

func holdsMarkerStart(part []byte) bool {
	for _, start := range ownMarkerStarts {
		if bytes.Contains(part, []byte("<!--"+start)) {
			return true
		}
	}
	return false
}

// replaceMarkerStarts replaces what stands between the start of a comment and
// the start of a marker's text.
func replaceMarkerStarts(part []byte, from, to string) []byte {
	for _, start := range ownMarkerStarts {
		part = bytes.ReplaceAll(part, []byte("<!--"+from+start), []byte("<!--"+to+start))
	}
	return part
}

// cdataStretch returns the length of the stretch part starts with that is one
// CDATA section, or that holds none, and which of the two it is.
func cdataStretch(part []byte) (length int, cdata bool) {
	at := func(open, end string, i int) int {
		n := bytes.Index(part[i+len(open):], []byte(end))
		if n < 0 {
			return len(part) // the parser reports what is not closed
		}
		return i + len(open) + n + len(end)
	}
	for i := 0; i < len(part); {
		rest := part[i:]
		switch {
		case bytes.HasPrefix(rest, []byte(cdataOpen)):
			if i > 0 {
				return i, false
			}
			return at(cdataOpen, cdataClose, 0), true
		case bytes.HasPrefix(rest, []byte("<!--")):
			i = at("<!--", "-->", i)
		case bytes.HasPrefix(rest, []byte("<?")):
			i = at("<?", "?>", i)
		default:
			n := bytes.IndexByte(rest[1:], '<')
			if n < 0 {
				return len(part), false
			}
			i += 1 + n
		}
	}
	return len(part), false
}
