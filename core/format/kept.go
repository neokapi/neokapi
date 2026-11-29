package format

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// ContentKeeper is implemented by a writer whose format does not keep every
// character of a block's content. A Markdown paragraph holds no white space
// at its ends: written with a space after its last word, it reads back
// without one.
//
// The change service asks it about an edit to content a file of the format
// holds. When the edit, as the format keeps it, is the content the file
// holds, the edit is unchanged. A writer that does not implement
// ContentKeeper declares that its format keeps content whole, and an edit its
// file does not take is refused as dropped. The operations matrix
// (core/formats/opsmatrix_kept_test.go) holds every built-in format to its
// declaration.
type ContentKeeper interface {
	// KeptRuns returns the part of runs the format keeps when they are the
	// content of b, the block as the format's reader read it. Content the
	// reader gave is kept whole, so KeptRuns returns it as it is, and
	// KeptRuns of its own result is that result. It never changes runs.
	//
	// Where the file holds an inline code as text, the result holds that
	// text: AsciiDoc writes a space at the start of a block as {sp} and
	// reads it back as the space.
	KeptRuns(b *model.Block, runs []model.Run) []model.Run
}

// TrimRunEdges returns a copy of runs without the characters of cutset at
// the start of the content and at its end, for a ContentKeeper whose format
// keeps none there. Only text at an end is trimmed: an inline code, a plural
// or a select there ends the trim. A text run the trim empties is left out.
func TrimRunEdges(runs []model.Run, cutset string) []model.Run {
	return TrimRunEnd(TrimRunStart(runs, cutset), cutset)
}

// TrimRunStart is TrimRunEdges for the start of the content alone, for a
// format that keeps at the end of a block what it does not keep at its start.
func TrimRunStart(runs []model.Run, cutset string) []model.Run {
	out := slices.Clone(runs)
	for len(out) > 0 && out[0].Text != nil {
		if text := strings.TrimLeft(out[0].Text.Text, cutset); text != "" {
			out[0] = withText(out[0], text)
			break
		}
		out = out[1:]
	}
	return out
}

// TrimRunEnd is TrimRunEdges for the end of the content alone.
func TrimRunEnd(runs []model.Run, cutset string) []model.Run {
	out := slices.Clone(runs)
	for n := len(out); n > 0 && out[n-1].Text != nil; n = len(out) {
		if text := strings.TrimRight(out[n-1].Text.Text, cutset); text != "" {
			out[n-1] = withText(out[n-1], text)
			break
		}
		out = out[:n-1]
	}
	return out
}

// withText returns the text run r holding text, as a copy when the text
// differs.
func withText(r model.Run, text string) model.Run {
	if r.Text.Text == text {
		return r
	}
	t := *r.Text
	t.Text = text
	r.Text = &t
	return r
}

// lineBreaks are the characters that end a line.
const lineBreaks = "\r\n"

// TrimEdgeLines returns a copy of runs without the line breaks at the ends
// of the content and the white space beyond them, for a ContentKeeper whose
// format ends a block at its line. At the end, the content is cut at the
// first line break of its trailing white space; at the start, after the last
// line break of its leading white space. White space in space that does not
// reach a line break is kept: "Hello \n" keeps the space, "Hello\n " keeps
// neither. As in TrimRunEdges, only text at an end is trimmed.
func TrimEdgeLines(runs []model.Run, space string) []model.Run {
	set := space + lineBreaks
	out := runs
	if head := edgeText(out, false, set); strings.ContainsAny(head, lineBreaks) {
		out = cutRuns(out, strings.LastIndexAny(head, lineBreaks)+1, false)
	}
	if tail := edgeText(out, true, set); strings.ContainsAny(tail, lineBreaks) {
		out = cutRuns(out, len(tail)-strings.IndexAny(tail, lineBreaks), true)
	}
	return slices.Clone(out)
}

// TrimEdgesWithLineBreaks returns a copy of runs without the white space at
// an end of the content when that white space holds a line break, for a
// ContentKeeper whose format drops such white space whole: "Hello \n" and
// "Hello\n " both keep "Hello", and "Hello " keeps the space. As in
// TrimRunEdges, only text at an end is trimmed.
func TrimEdgesWithLineBreaks(runs []model.Run, space string) []model.Run {
	set := space + lineBreaks
	out := runs
	if head := edgeText(out, false, set); strings.ContainsAny(head, lineBreaks) {
		out = cutRuns(out, len(head), false)
	}
	if tail := edgeText(out, true, set); strings.ContainsAny(tail, lineBreaks) {
		out = cutRuns(out, len(tail), true)
	}
	return slices.Clone(out)
}

// edgeText returns the characters of set at the start of the content, or at
// its end, across the text runs there.
func edgeText(runs []model.Run, atEnd bool, set string) string {
	var edge string
	for i := range runs {
		r := runs[i]
		if atEnd {
			r = runs[len(runs)-1-i]
		}
		if r.Text == nil {
			break
		}
		text := r.Text.Text
		var kept string
		if atEnd {
			kept = text[len(strings.TrimRight(text, set)):]
			edge = kept + edge
		} else {
			kept = text[:len(text)-len(strings.TrimLeft(text, set))]
			edge += kept
		}
		if len(kept) < len(text) {
			break
		}
	}
	return edge
}

// cutRuns returns runs without n bytes of text at the start, or at the end.
// The bytes are in the text runs there (edgeText); a run the cut empties is
// left out. runs itself is not changed.
func cutRuns(runs []model.Run, n int, atEnd bool) []model.Run {
	out := slices.Clone(runs)
	for n > 0 && len(out) > 0 {
		at := 0
		if atEnd {
			at = len(out) - 1
		}
		text := out[at].Text.Text
		if len(text) <= n {
			n -= len(text)
			out = slices.Delete(out, at, at+1)
			continue
		}
		if atEnd {
			out[at] = withText(out[at], text[:len(text)-n])
		} else {
			out[at] = withText(out[at], text[n:])
		}
		n = 0
	}
	return out
}
