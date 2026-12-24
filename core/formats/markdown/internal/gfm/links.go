package gfm

import (
	"bytes"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// linkParser reads an address written without markup as a link.
type linkParser struct{}

func (linkParser) Trigger() []byte {
	// ' ' stands for any white space and for the start of a line.
	return []byte{' ', '*', '_', '~', '('}
}

func (linkParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	if pc.IsInLinkLabel() {
		return nil
	}
	line, segment := block.PeekLine()
	consumes := 0
	start := segment.Start
	switch line[0] {
	case ' ', '*', '_', '~', '(':
		consumes++
		start++
		line = line[1:]
	}

	kind := ast.AutoLinkURL
	var protocol []byte
	var stop int
	if bytes.HasPrefix(line, []byte("www.")) {
		stop = wwwEnd(line)
		protocol = []byte("http")
	} else {
		stop = urlEnd(line)
	}
	if stop < 0 {
		if stop = emailEnd(line); stop < 0 {
			return nil
		}
		kind = ast.AutoLinkEmail
	}

	if consumes != 0 {
		ast.MergeOrAppendTextSegment(parent, segment.WithStop(segment.Start+1))
	}
	stop = trimEnd(line, stop)
	block.Advance(consumes + stop)
	link := ast.NewAutoLink(kind, ast.NewTextSegment(text.NewSegment(start, start+stop)))
	link.Protocol = protocol
	return link
}

// maxHost is the longest host name an address may have before its last dot.
const maxHost = 256

// The characters an address may hold beside letters and digits.
const (
	hostMarks = "-@:%._+~#="
	pathMarks = "-@:%_+.~#!?&/=();,'\">^{}[]`"
)

// urlEnd is where the address with a protocol at the start of the line ends,
// or -1.
func urlEnd(line []byte) int {
	for _, protocol := range []string{"http://", "https://", "ftp://"} {
		if !bytes.HasPrefix(line, []byte(protocol)) {
			continue
		}
		end := hostEnd(line, len(protocol))
		if end < 0 {
			return -1
		}
		if end+1 < len(line) && line[end] == ':' && util.IsNumeric(line[end+1]) {
			for end++; end < len(line) && util.IsNumeric(line[end]); end++ {
			}
		}
		return pathEnd(line, end, pathMarks+"$")
	}
	return -1
}

// wwwEnd is where the address that starts the line with www. ends, or -1. It
// takes no port and no dollar sign, as in goldmark.
func wwwEnd(line []byte) int {
	end := hostEnd(line, len("www."))
	if end < 0 {
		return -1
	}
	return pathEnd(line, end, pathMarks)
}

// hostEnd is where the host name from start ends: after the letters that
// follow its last dot. It is -1 when there is no such dot within maxHost.
func hostEnd(line []byte, start int) int {
	run := start
	for run < len(line) && run-start <= maxHost && isAddress(line[run], hostMarks) {
		run++
	}
	for dot := run - 1; dot > start; dot-- {
		if line[dot] != '.' || dot+1 == len(line) || !isLower(line[dot+1]) {
			continue
		}
		end := dot + 1
		for end < len(line) && isLower(line[end]) {
			end++
		}
		return end
	}
	return -1
}

// pathEnd is where the path, query or fragment from start ends, or start when
// there is none.
func pathEnd(line []byte, start int, marks string) int {
	if start == len(line) || (line[start] != '/' && line[start] != '#' && line[start] != '?') {
		return start
	}
	end := start + 1
	for end < len(line) && isAddress(line[end], marks) {
		end++
	}
	return end
}

func isAddress(b byte, marks string) bool {
	return util.IsAlphaNumeric(b) || strings.IndexByte(marks, b) >= 0
}

func isLower(b byte) bool { return 'a' <= b && b <= 'z' }

// emailEnd is where the email address at the start of the line ends, or -1.
func emailEnd(line []byte) int {
	if len(line) > 0 && util.IsPunct(line[0]) {
		return -1
	}
	stop := util.FindEmailIndex(line)
	if stop < 0 {
		return -1
	}
	at := bytes.IndexByte(line, '@')
	if bytes.IndexByte(line[at:stop-1], '.') < 0 {
		return -1
	}
	if line[stop-1] == '.' {
		stop--
	}
	if stop < len(line) && (line[stop] == '-' || line[stop] == '_') {
		return -1
	}
	return stop
}

// trimEnd leaves out the punctuation that closes the sentence around an
// address, a closing parenthesis the address did not open, and an entity.
func trimEnd(line []byte, stop int) int {
	opening := bytes.Count(line[:stop], []byte{'('})
	closing := bytes.Count(line[:stop], []byte{')'})
	for stop > 1 {
		switch line[stop-1] {
		case '?', '!', '.', ',', ':', '*', '_', '~':
			stop--
		case ')':
			if closing <= opening {
				return stop
			}
			closing--
			stop--
		case ';':
			j := stop - 2
			for j > 0 && util.IsAlphaNumeric(line[j]) {
				j--
			}
			if j == stop-2 || line[j] != '&' {
				return stop
			}
			stop = j
		default:
			return stop
		}
	}
	return stop
}
