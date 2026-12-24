// An icon in the translation of a WordprocessingML paragraph. A translation is
// written with the inline codes it holds and the properties all runs of the
// paragraph share. An icon needs more: it is a private-use character that only
// the font of its own run draws, and any other font shows an empty box. So the
// writer gives an icon of a translation the run of that icon in the source.

package openxml

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// translatedIcons splits the text runs of a block's translation at the icons its
// source holds, and gives for each text run of the result the source text run
// it takes its properties from, or -1 for the properties the whole paragraph
// shares. It reports false when the translation holds none of these icons.
func (w *Writer) translatedIcons(block *model.Block, target []model.Run) ([]model.Run, []int, bool) {
	if w.writesSource(block) || !slices.ContainsFunc(target, hasIcon) {
		return nil, nil, false
	}
	read, ok := w.sourceAsRead(block)
	if !ok {
		return nil, nil, false
	}
	icons := map[rune][]int{} // the source text runs that hold an icon, in order
	var texts []int           // the source text run of each stretch of other text
	n := 0
	for _, r := range read {
		if r.Text == nil || r.Text.Text == "" {
			continue
		}
		for _, piece := range splitAtIcons(r.Text.Text, isIcon) {
			if c := []rune(piece)[0]; isIcon(c) {
				icons[c] = append(icons[c], n)
			} else {
				texts = append(texts, n)
			}
		}
		n++
	}
	// With as many text runs as the source, each one is the translation of the
	// run in its place. Otherwise each stretch of text is, when there are as many.
	inPlace := countTextRuns(target) == n

	type piece struct {
		text    string
		in      int // the target run it is part of
		source  int
		stretch int // for other text, the number of its stretch
	}
	var pieces []piece
	known := func(c rune) bool { return len(icons[c]) > 0 }
	found, stretches, run := false, 0, 0
	for at, r := range target {
		if r.Text == nil || r.Text.Text == "" {
			continue
		}
		for _, text := range splitAtIcons(r.Text.Text, known) {
			p := piece{text: text, in: at, source: -1, stretch: stretches}
			if c := []rune(text)[0]; known(c) {
				// Of two runs with one icon, the one in its place, or the next.
				i := 0
				if inPlace {
					i = max(slices.Index(icons[c], run), 0)
				}
				p.source, found = icons[c][i], true
				if len(icons[c]) > 1 {
					icons[c] = slices.Delete(icons[c], i, i+1)
				}
			} else {
				// A source run of icons alone has no use for text.
				if inPlace && slices.Contains(texts, run) {
					p.source = run
				}
				stretches++
			}
			pieces = append(pieces, p)
		}
		run++
	}
	if stretches == len(texts) {
		for i, p := range pieces {
			if p.source < 0 {
				pieces[i].source = texts[p.stretch]
			}
		}
	}

	var out []model.Run
	var source []int
	for at, r := range target {
		if r.Text == nil || r.Text.Text == "" {
			out = append(out, r)
			continue
		}
		for from := len(source); len(pieces) > 0 && pieces[0].in == at; pieces = pieces[1:] {
			if n := len(source); n > from && source[n-1] == pieces[0].source {
				out[len(out)-1].Text.Text += pieces[0].text
				continue
			}
			text := *r.Text
			text.Text = pieces[0].text
			out = append(out, model.Run{Text: &text})
			source = append(source, pieces[0].source)
		}
	}
	return out, source, found
}

func hasIcon(r model.Run) bool {
	return r.Text != nil && strings.ContainsFunc(r.Text.Text, isIcon)
}

// splitAtIcons cuts text so that each character icon reports stands alone.
func splitAtIcons(text string, icon func(rune) bool) (out []string) {
	from := 0
	for i, c := range text {
		if !icon(c) {
			continue
		}
		if i > from {
			out = append(out, text[from:i])
		}
		from = i + len(string(c))
		out = append(out, text[i:from])
	}
	if from < len(text) {
		out = append(out, text[from:])
	}
	return out
}
