package model

import (
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// TextEdit replaces the half-open range [Start, End) of a run sequence's own
// text (SequenceText) with Replacement. Offsets count Unicode code points, the
// unit the wire and Anchor share; a detector that reports byte offsets converts
// them with RangeAnchorForBytes. Edits passed to ApplyTextEdits must be sorted
// by Start and non-overlapping.
type TextEdit struct {
	Start       int
	End         int
	Replacement string
}

// HasStructuredRuns reports whether a run sequence contains plural or select
// runs. Their text lives in nested forms that a position in the sequence's own
// text does not reach; an edit inside one addresses the form by its RunPath.
func HasStructuredRuns(runs []Run) bool {
	for _, r := range runs {
		if r.Plural != nil || r.Select != nil {
			return true
		}
	}
	return false
}

// SequenceText returns the text a run sequence holds itself: the text of its
// text runs, in order. Every other run, a plural or a select included, has
// zero width. For a sequence with no plural or select it equals RunsText;
// TextEdit offsets index it.
func SequenceText(runs []Run) string {
	var b strings.Builder
	for _, r := range runs {
		if r.Text != nil {
			b.WriteString(r.Text.Text)
		}
	}
	return b.String()
}

// ApplyTextEdits applies code-point edits to a run sequence's own text
// (SequenceText). Malformed input returns the runs unchanged.
//
// An edit is first narrowed to the words it changes (NarrowTextEdit). The new
// text stands where the first replaced character stood, and a code strictly
// inside the replaced range that survives goes behind it. The codes keep their
// order. A code that is not deletable (runDeletable) always survives. Of the
// deletable ones:
//
//   - A paired code goes when the edit leaves no text and no code inside it.
//   - A paired code without text, such as a link around an image, and a
//     standalone code go when they are strictly inside a replaced range.
//
// Untouched text keeps its TextRun.NoTranslate. Replacement text is marked
// when every code point it replaces was, an insertion when both its
// neighbors are.
func ApplyTextEdits(runs []Run, edits []TextEdit) []Run {
	if len(edits) == 0 {
		return runs
	}

	// The sequence's own text as code points, each with its run's flag, and
	// the inline-code runs with their code-point position and original index.
	type codeAt struct {
		pos    int
		runIdx int
		run    Run
	}
	var (
		old   []rune
		oldNT []bool
		codes []codeAt
	)
	for i, r := range runs {
		if r.Text == nil {
			codes = append(codes, codeAt{pos: len(old), runIdx: i, run: r})
			continue
		}
		for _, c := range r.Text.Text {
			old = append(old, c)
			oldNT = append(oldNT, r.Text.NoTranslate)
		}
	}

	// Reject overlapping or out-of-range edits, then build the edited text.
	cursor := 0
	for _, e := range edits {
		if e.Start < cursor || e.End < e.Start || e.End > len(old) {
			return runs
		}
		cursor = e.End
	}
	narrowed := make([]TextEdit, len(edits))
	for i, e := range edits {
		narrowed[i] = NarrowTextEdit(old, e)
	}
	edits = narrowed
	newText := make([]rune, 0, len(old))
	newNT := make([]bool, 0, len(old))
	cursor = 0
	for _, e := range edits {
		newText = append(newText, old[cursor:e.Start]...)
		newNT = append(newNT, oldNT[cursor:e.Start]...)
		flag := replacementNoTranslate(oldNT, e.Start, e.End)
		for _, c := range e.Replacement {
			newText = append(newText, c)
			newNT = append(newNT, flag)
		}
		cursor = e.End
	}
	newText = append(newText, old[cursor:]...)
	newNT = append(newNT, oldNT[cursor:]...)

	ix := newTextEditIndex(edits)

	// A placement inserts a code into newText at newPos; seq keeps the original
	// document order stable when several codes land on one position.
	type placement struct {
		newPos int
		seq    int
		run    Run
	}
	var places []placement

	// Pair PcOpen with its PcClose by ID and resolve each as a span; anything
	// left over (placeholders, subs, structures, unbalanced halves) is handled
	// standalone, and first, because a span is kept around a code that survives.
	openAt := make(map[string]int, len(codes))
	openOf := make([]int, len(codes)) // for a paired close, the index of its open
	paired := make([]bool, len(codes))
	for i, c := range codes {
		openOf[i] = -1
		switch {
		case c.run.PcOpen != nil:
			openAt[c.run.PcOpen.ID] = i
		case c.run.PcClose != nil:
			oi, ok := openAt[c.run.PcClose.ID]
			if !ok {
				continue // unbalanced close: treat as standalone below
			}
			delete(openAt, c.run.PcClose.ID)
			paired[oi], paired[i] = true, true
			openOf[i] = oi
		}
	}

	// keptAt is the new position of a code that survives, -1 for one that does
	// not.
	keptAt := make([]int, len(codes))
	keep := func(i, newPos int) {
		keptAt[i] = newPos
		places = append(places, placement{newPos, codes[i].runIdx, codes[i].run})
	}
	for i, c := range codes {
		keptAt[i] = -1
		if paired[i] || ix.strictlyInside(c.pos) && runDeletable(c.run) {
			continue // a half of a span, or a code that may go with its text
		}
		keep(i, ix.mapPos(c.pos))
	}

	// Spans, in the order they close, so an inner one is resolved before the
	// span around it.
	for i, c := range codes {
		oi := openOf[i]
		if oi < 0 {
			continue
		}
		op := codes[oi]
		newOpen, newClose := ix.mapPos(op.pos), ix.mapPos(c.pos)
		switch {
		case newClose > newOpen:
			// Span still covers text: keep both halves, balanced.
			keep(oi, newOpen)
			keep(i, newClose)
		case !runDeletable(op.run),
			op.pos == c.pos && !ix.strictlyInside(op.pos),
			slices.Contains(keptAt[oi+1:i], newOpen):
			// It covers no text and stays: it may not be deleted, no edit
			// removed text around or in it, or a code is left in it.
			keep(oi, newOpen)
			keep(i, newOpen)
		}
		// Otherwise the edit emptied it and it may go: drop both halves.
	}

	sort.SliceStable(places, func(a, b int) bool {
		if places[a].newPos != places[b].newPos {
			return places[a].newPos < places[b].newPos
		}
		return places[a].seq < places[b].seq
	})

	out := make([]Run, 0, len(runs)+len(places))
	tc := 0
	for _, pl := range places {
		out = appendFlaggedText(out, newText[tc:pl.newPos], newNT[tc:pl.newPos])
		out = append(out, pl.run)
		tc = pl.newPos
	}
	out = appendFlaggedText(out, newText[tc:], newNT[tc:])
	return mergeAdjacentRuns(out)
}

// replacementNoTranslate reports whether text replacing [start, end) of a
// sequence whose code points carry the flags nt is itself marked NoTranslate:
// when every replaced code point was, or, for an insertion, when the code
// points on both sides of it are.
func replacementNoTranslate(nt []bool, start, end int) bool {
	if start < end {
		for _, f := range nt[start:end] {
			if !f {
				return false
			}
		}
		return true
	}
	return start > 0 && start < len(nt) && nt[start-1] && nt[start]
}

// appendFlaggedText appends text as text runs, starting a new run wherever the
// NoTranslate flag changes.
func appendFlaggedText(out []Run, text []rune, nt []bool) []Run {
	for i := 0; i < len(text); {
		j := i + 1
		for j < len(text) && nt[j] == nt[i] {
			j++
		}
		out = append(out, Run{Text: &TextRun{Text: string(text[i:j]), NoTranslate: nt[i]}})
		i = j
	}
	return out
}

// textEditIndex maps positions across a sorted, non-overlapping set of edits
// in logarithmic time, so a block with many codes and many edits is rewritten
// in time linear in its length.
type textEditIndex struct {
	edits []TextEdit
	n     []int // the code points of each replacement
	delta []int // delta[i] is the length change of edits[:i]
}

func newTextEditIndex(edits []TextEdit) textEditIndex {
	ix := textEditIndex{edits: edits, n: make([]int, len(edits)), delta: make([]int, len(edits)+1)}
	for i, e := range edits {
		ix.n[i] = utf8.RuneCountInString(e.Replacement)
		ix.delta[i+1] = ix.delta[i] + ix.n[i] - (e.End - e.Start)
	}
	return ix
}

// mapPos maps a code-point position in the original text to the
// corresponding position in the edited text. A position inside a replaced range
// or at its end, an insertion's included, follows the edit; one at an edit's
// start precedes it.
func (ix textEditIndex) mapPos(p int) int {
	i := sort.Search(len(ix.edits), func(i int) bool { return ix.edits[i].End > p })
	if i < len(ix.edits) && ix.edits[i].Start < p {
		return ix.edits[i].Start + ix.delta[i] + ix.n[i]
	}
	return p + ix.delta[i]
}

// strictlyInside reports whether p lies strictly inside some replaced range
// (boundary positions do not count).
func (ix textEditIndex) strictlyInside(p int) bool {
	i := sort.Search(len(ix.edits), func(i int) bool { return ix.edits[i].End > p })
	return i < len(ix.edits) && ix.edits[i].Start < p
}

// runDeletable reports whether an inline-code run may be removed when the text
// it applies to is edited away. A character reference stands for characters,
// so an edit that replaces them removes it, whatever its constraints say.
// Otherwise it reads the run's own RunConstraints when set, or resolves the
// default from the vocabulary by semantic type. Sub runs reference a subblock
// and are never deletable, nor is a plural or a select; text runs are not
// codes.
func runDeletable(r Run) bool {
	switch {
	case r.Ph != nil:
		if _, ok := CharacterReference(r.Ph); ok {
			return true
		}
		if r.Ph.Constraints != nil {
			return r.Ph.Constraints.Deletable
		}
		return vocabDeletable(r.Ph.Type)
	case r.PcOpen != nil:
		if r.PcOpen.Constraints != nil {
			return r.PcOpen.Constraints.Deletable
		}
		return vocabDeletable(r.PcOpen.Type)
	}
	return false
}

func vocabDeletable(typeName string) bool {
	if info := defaultEditVocab().LookupOrFallback(typeName); info != nil {
		return info.Constraints.Deletable
	}
	return false
}

// mergeAdjacentRuns coalesces consecutive text runs with the same NoTranslate
// flag (which an edit can produce where a replacement abuts untouched text)
// into one, allocating fresh TextRun values so the caller's input is never
// mutated in place.
func mergeAdjacentRuns(runs []Run) []Run {
	out := make([]Run, 0, len(runs))
	for _, r := range runs {
		if r.Text != nil && len(out) > 0 {
			if last := out[len(out)-1].Text; last != nil && last.NoTranslate == r.Text.NoTranslate {
				out[len(out)-1].Text = &TextRun{Text: last.Text + r.Text.Text, NoTranslate: last.NoTranslate}
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

// defaultEditVocab is the process-wide default vocabulary, which resolves a
// code's editing constraints when a run carries none of its own. It is the
// shared DefaultVocabulary registry.
func defaultEditVocab() *VocabularyRegistry { return DefaultVocabulary() }
