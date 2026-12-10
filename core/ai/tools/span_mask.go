package tools

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// A span a keep_span rule picks is masked by POSITION, unlike a
// do-not-translate term: the reader recorded where its words are, so only
// those words are replaced, and the same words elsewhere in the block (an
// "a" kept as code beside every other "a") stay translatable.

// keepSentinelRe matches a kept span's sentinel case-insensitively, for the
// reason dntSentinelRe does. The capture group is the span's index.
var keepSentinelRe = regexp.MustCompile(`(?i)\[\[KEEP_(\d+)\]\]`)

func keepSentinel(i int) string { return fmt.Sprintf("[[KEEP_%d]]", i) }

// blockMask is what one block's translation hides from the model: the
// do-not-translate terms, masked by text in the rendered prompt, and the
// kept spans, already replaced by sentinels in the source runs the paths
// read (spans maps a sentinel's index to the words).
type blockMask struct {
	terms []string
	spans map[int]string
}

// mask masks the terms in text and returns the masked text and the function
// that puts every term and kept span back in a reply.
func (m blockMask) mask(text string) (string, func(string) string) {
	masked, terms := dntMask(text, m.terms)
	return masked, func(reply string) string { return m.original(dntRestore(reply, terms)) }
}

// original replaces each kept span's sentinel in text with its words.
func (m blockMask) original(text string) string {
	if len(m.spans) == 0 || text == "" {
		return text
	}
	return keepSentinelRe.ReplaceAllStringFunc(text, func(match string) string {
		idx, err := strconv.Atoi(keepSentinelRe.FindStringSubmatch(match)[1])
		if words, ok := m.spans[idx]; err == nil && ok {
			return words
		}
		return match
	})
}

// restoreRuns replaces each kept span's sentinel in the text runs of runs
// with its words: a sentinel the source runs carried into the target
// (model.RestoreNonTranslatable copies a protected code's source text) comes
// back as the words. The runs are copied, never changed in place.
func (m blockMask) restoreRuns(runs []model.Run) []model.Run {
	if len(m.spans) == 0 {
		return runs
	}
	out := slices.Clone(runs)
	for i, r := range out {
		if r.Text == nil {
			continue
		}
		if text := m.original(r.Text.Text); text != r.Text.Text {
			tr := *r.Text
			tr.Text = text
			out[i].Text = &tr
		}
	}
	return out
}

// maskKeptSpans returns a copy of runs with the words of each range in kept
// replaced by a sentinel, and the index→words map that restores them.
//
// A range is masked when it addresses top-level runs (no path into a
// plural or select), covers only text runs and some words, and does not
// overlap a range masked before it. Any other range is left as it is, and a
// translation that changes its words is reported by the spans check.
func maskKeptSpans(runs []model.Run, kept []model.Anchor) ([]model.Run, map[int]string) {
	type cut struct {
		first, last int // the runs the words occupy, inclusive
		from, to    int // rune offsets into first and last
	}
	var cuts []cut
	for _, a := range kept {
		if a.Kind != model.AnchorRange || len(a.Path) > 0 || !a.InBounds(runs) || a.IsEmpty() {
			continue
		}
		c := cut{first: a.Start.Run, last: a.End.Run, from: a.Start.Offset, to: a.End.Offset}
		if c.to == 0 && c.last > c.first {
			c.last--
			c.to = -1 // to the end of the run
		}
		if c.first >= len(runs) || c.last >= len(runs) {
			continue
		}
		textOnly := true
		for i := c.first; i <= c.last; i++ {
			textOnly = textOnly && runs[i].Text != nil
		}
		if !textOnly {
			continue
		}
		if c.to < 0 {
			c.to = len([]rune(runs[c.last].Text.Text))
		}
		cuts = append(cuts, c)
	}
	slices.SortStableFunc(cuts, func(a, b cut) int {
		if a.first != b.first {
			return a.first - b.first
		}
		return a.from - b.from
	})

	out := slices.Clone(runs)
	restore := map[int]string{}
	prevLast, prevTo := -1, 0
	var accepted []cut
	for _, c := range cuts {
		if c.first < prevLast || (c.first == prevLast && c.from < prevTo) {
			continue // overlaps the span before it
		}
		accepted = append(accepted, c)
		prevLast, prevTo = c.last, c.to
	}
	// Replace from the last span back, so the positions of earlier spans hold.
	for i, c := range slices.Backward(accepted) {
		first := []rune(out[c.first].Text.Text)
		last := []rune(out[c.last].Text.Text)
		var words string
		if c.first == c.last {
			words = string(first[c.from:c.to])
		} else {
			var b strings.Builder
			b.WriteString(string(first[c.from:]))
			for j := c.first + 1; j < c.last; j++ {
				b.WriteString(out[j].Text.Text)
			}
			b.WriteString(string(last[:c.to]))
			words = b.String()
		}
		if words == "" {
			continue
		}
		tr := *out[c.first].Text
		tr.Text = string(first[:c.from]) + keepSentinel(i) + string(last[c.to:])
		merged := model.Run{Text: &tr}
		out = slices.Concat(out[:c.first], []model.Run{merged}, out[c.last+1:])
		restore[i] = words
	}
	if len(restore) == 0 {
		return runs, nil
	}
	return out, restore
}
