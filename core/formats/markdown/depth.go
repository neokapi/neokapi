package markdown

import (
	"bytes"

	"github.com/neokapi/neokapi/core/safeio"
)

// checkDepth returns an error when the quotes and lists of content may be nested
// deeper than safeio.DefaultMaxDepth. name is the document, for the message. The
// parser is slow on such a document, so this runs before it.
func checkDepth(content []byte, name string) error {
	if maxContainers(content, safeio.DefaultMaxDepth) > safeio.DefaultMaxDepth {
		return safeio.TooDeep(safeio.DefaultMaxDepth, name)
	}
	return nil
}

// maxContainers returns a number that is never lower than the most quotes and
// list items open at one place of content. It stops at the first one over limit.
//
// A line can hold open only what it repeats: a quote by its ">", a list item by
// an indent of two columns or more, and no more items than were open before it.
// The one exception is a line of text that goes on with a paragraph. It needs
// neither, and so the count goes down only after a blank line.
func maxContainers(content []byte, limit int) int {
	open, most, blank := 0, 0, true
	for line := range bytes.Lines(content) {
		if len(bytes.TrimRight(line, " \t\r\n")) == 0 {
			blank = true
			continue
		}
		indent, markers := containerPrefix(line)
		if n := min(indent/2, open) + markers; n > open || blank {
			open = n
		}
		blank = false
		if most = max(most, open); most > limit {
			break
		}
	}
	return most
}

// containerPrefix reads the start of a line up to its text. It returns the
// columns of space in it, where a tab goes on to the next multiple of four, and
// the markers that open or repeat a quote or a list item.
func containerPrefix(line []byte) (indent, markers int) {
	rule := ruleStart(line)
	col := 0
	for i := 0; i < len(line); {
		switch c := line[i]; {
		case c == ' ':
			indent, col, i = indent+1, col+1, i+1
			continue
		case c == '\t':
			n := 4 - col%4
			indent, col, i = indent+n, col+n, i+1
			continue
		case i >= rule:
			return indent, markers
		}
		n := markerLen(line[i:])
		if n == 0 {
			return indent, markers
		}
		markers, col, i = markers+1, col+n, i+n
	}
	return indent, markers
}

// markerLen returns the length of the quote or list marker at the start of s,
// or 0 when there is none. A list marker ends at a space or at the end of the line.
func markerLen(s []byte) int {
	n := 1
	switch c := s[0]; {
	case c == '>':
		return 1
	case c == '-' || c == '+' || c == '*':
	case '0' <= c && c <= '9':
		for n < len(s) && n < 10 && '0' <= s[n] && s[n] <= '9' {
			n++
		}
		if n == len(s) || s[n] != '.' && s[n] != ')' {
			return 0
		}
		n++
	default:
		return 0
	}
	if n < len(s) && !bytes.ContainsRune([]byte(" \t\r\n"), rune(s[n])) {
		return 0
	}
	return n
}

// ruleStart returns where a thematic break may start in line, or the length of
// the line. Three or more "-" or "*" with nothing else after them open no list.
func ruleStart(line []byte) int {
	for _, mark := range []string{"-", "*"} {
		start := len(bytes.TrimRight(line, mark+" \t\r\n"))
		if bytes.Count(line[start:], []byte(mark)) >= 3 {
			return start
		}
	}
	return len(line)
}
