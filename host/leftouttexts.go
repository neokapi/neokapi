package host

import (
	"fmt"
	"io"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/termtext"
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

// The longest name of a tool and the longest reason a line shows, in characters.
const (
	maxToolName = 60
	maxReason   = 500
)

// leftOutLines returns a line for each text the tools sent no request for,
// which names it by its file and its place there. The lines of a tool that did
// not look at some texts come first.
func leftOutLines(tools ...tool.Tool) []string {
	var held []*redaction.HeldError
	var lines []string
	for _, t := range tools {
		if r, ok := t.(notReadReporter); ok {
			for _, line := range r.NotRead() {
				// The line can hold an error a recognizer wrote.
				lines = append(lines, termtext.Plain(line, maxReason))
			}
		}
		if r, ok := t.(leftOutReporter); ok {
			held = append(held, r.LeftOut()...)
		}
	}
	for i, h := range held {
		if i == maxLeftOutLines {
			lines = append(lines, fmt.Sprintf("no draft for %d more blocks, for the same reason", len(held)-i))
			break
		}
		lines = append(lines, "no draft for "+h.Error())
	}
	return lines
}

// keptTextLines returns a line for each step that left texts of a document out
// of the run. The file the run wrote keeps those texts (flow.LeftOut).
func keptTextLines(left []flow.LeftOutTexts) []string {
	lines := make([]string, 0, len(left))
	for _, l := range left {
		it := "it"
		if len(l.Texts) > 1 {
			it = "them"
		}
		lines = append(lines, fmt.Sprintf("%s left out %s. The file keeps %s as the step received %[3]s",
			termtext.Plain(l.Step, maxToolName), l.Numbers(maxLeftOutLines), it))
	}
	return lines
}

// warnKeptTexts returns the FileRunnerConfig.LeftOut of a run that reports to w.
func warnKeptTexts(w io.Writer) func(path string, left []flow.LeftOutTexts) {
	return func(path string, left []flow.LeftOutTexts) {
		for _, line := range keptTextLines(left) {
			fmt.Fprintf(w, "warning: %s: %s\n", termtext.Path(path), line)
		}
	}
}
