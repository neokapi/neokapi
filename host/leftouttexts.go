package host

import (
	"fmt"

	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/tool"
)

// leftOutReporter is a producer that can name the texts it sent no request
// for, because the request still held a value a redaction rule withholds.
type leftOutReporter interface {
	LeftOut() []*redaction.HeldError
}

// notReadReporter is a producer that can say which texts it did not look at.
type notReadReporter interface {
	NotRead() []string
}

// maxLeftOutLines bounds how many of those texts a run names.
const maxLeftOutLines = 10

// leftOutLines returns a line for each text the tools sent no request for,
// which names it by its file and its place there. The lines of a tool that did
// not look at some texts come first.
func leftOutLines(tools ...tool.Tool) []string {
	var held []*redaction.HeldError
	var lines []string
	for _, t := range tools {
		if r, ok := t.(notReadReporter); ok {
			lines = append(lines, r.NotRead()...)
		}
		if r, ok := t.(leftOutReporter); ok {
			held = append(held, r.LeftOut()...)
		}
	}
	for i, h := range held {
		if i == maxLeftOutLines {
			lines = append(lines, fmt.Sprintf("no draft for %d more texts, for the same reason", len(held)-i))
			break
		}
		lines = append(lines, "no draft for "+h.Error())
	}
	return lines
}
