package html

import (
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

var _ format.ContentKeeper = (*Writer)(nil)

// htmlSpace is the white space HTML collapses, line breaks aside.
const htmlSpace = " \t\f"

// crNormalizer replaces a carriage return, alone or before a line feed, with
// the line feed an HTML parser reads it as.
var crNormalizer = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// KeptRuns implements format.ContentKeeper. It answers for the EPUB writer
// too, whose content documents the HTML reader reads.
func (w *Writer) KeptRuns(b *model.Block, runs []model.Run) []model.Run {
	return KeptRuns(b, runs)
}

// KeptRuns returns runs as HTML keeps them when they are the content of b,
// as the reader gives the text it reads back.
//
// In the text of an element, a line break and the white space around it read
// as one space. A run of text that holds a line break keeps no white space at
// its ends: the reader takes it for the layout of the source. A written edit
// keeps the line breaks of the element's source. So an end keeps a space or
// a tab only where the source held one there. Text that is not the whole of
// its element (a text() step in its name) keeps no white space at its ends,
// which the reader gives to the markup beside it. Preformatted text keeps its
// white space. An attribute value keeps it too, with a carriage return read
// as a line feed.
func KeptRuns(b *model.Block, runs []model.Run) []model.Run {
	switch {
	case b == nil || b.PreserveWhitespace:
		return runs
	case b.IsReferent:
		return normalizeCR(runs)
	case isTextStep(b.Name):
		return format.TrimRunEdges(runs, htmlSpace+"\r\n")
	}
	read, _ := b.SourceAsRead()
	return keptElementText(runs, editText(format.TrimRunStart(read, htmlSpace)) != editText(read),
		editText(format.TrimRunEnd(read, htmlSpace)) != editText(read))
}

// isTextStep reports whether the last step of a block's structural name is
// a text node's.
func isTextStep(name string) bool {
	step := name[strings.LastIndex(name, "/")+1:]
	return strings.HasPrefix(step, textStepName)
}

// keptElementText returns the text of an element as the reader gives it
// (peelEdgeNewlinesFromRuns, collapseInternalNewlineRuns). Adjacent text runs
// are one run here, as they are one run of the written element. spaceAtStart
// and spaceAtEnd say the source holds white space at that end, on a line of
// its own text; at an end where it holds none, no white space is kept.
func keptElementText(runs []model.Run, spaceAtStart, spaceAtEnd bool) []model.Run {
	var out []model.Run
	for _, r := range runs {
		if n := len(out); r.Text != nil && n > 0 && out[n-1].Text != nil {
			t := *out[n-1].Text
			t.Text += r.Text.Text
			t.NoTranslate = t.NoTranslate && r.Text.NoTranslate
			out[n-1].Text = &t
			continue
		}
		out = append(out, r)
	}
	if len(out) > 0 && out[0].Text != nil && (!spaceAtStart || containsNewline(out[0].Text.Text)) {
		out = setText(out, 0, trimLeadingHTMLWhitespace(out[0].Text.Text))
	}
	if n := len(out); n > 0 && out[n-1].Text != nil && (!spaceAtEnd || containsNewline(out[n-1].Text.Text)) {
		out = setText(out, n-1, trimTrailingHTMLWhitespace(out[n-1].Text.Text))
	}
	for i, r := range out {
		if r.Text != nil && containsNewline(r.Text.Text) {
			out = setText(out, i, collapseWhitespaceRunsContainingNewline(r.Text.Text))
		}
	}
	if len(out) == len(runs) && editText(out) == editText(runs) {
		return runs
	}
	return out
}

// setText returns runs with the text run at i holding text, or without it
// when text is empty. The run is copied, so runs given to KeptRuns are not
// changed.
func setText(runs []model.Run, i int, text string) []model.Run {
	if text == "" {
		return append(runs[:i:i], runs[i+1:]...)
	}
	t := *runs[i].Text
	t.Text = text
	runs[i].Text = &t
	return runs
}

// editText renders runs for a comparison.
func editText(runs []model.Run) string { return model.RunsEditText(runs) }

// normalizeCR returns runs with each carriage return in their text read as
// the parser reads it. runs itself is not changed.
func normalizeCR(runs []model.Run) []model.Run {
	var out []model.Run
	for i, r := range runs {
		if r.Text == nil || !strings.Contains(r.Text.Text, "\r") {
			continue
		}
		if out == nil {
			out = append([]model.Run(nil), runs...)
		}
		t := *r.Text
		t.Text = crNormalizer.Replace(t.Text)
		out[i].Text = &t
	}
	if out == nil {
		return runs
	}
	return out
}
