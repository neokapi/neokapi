package model

import (
	"slices"
	"sort"
	"strings"
	"unicode"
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
// text stands where the first replaced character stood, in front of the codes
// strictly inside the replaced range. Text that is only added goes into a
// paired code when all of the edit's range lies in the code, and beside it
// otherwise. The codes keep their order. Only a deletable one can go
// (runDeletable):
//
//   - A paired code, when the edit leaves no text and no code inside it.
//   - A standalone code or a pair without text, strictly inside a replaced
//     range.
//
// Untouched text keeps its TextRun.NoTranslate. Replacement text is marked
// when every code point it replaces was, added text when all of the edit's range
// was, and an insertion when both its neighbors are.
func ApplyTextEdits(runs []Run, edits []TextEdit) []Run {
	if len(edits) == 0 {
		return runs
	}

	// The sequence's own text as code points, each with its run's flag, and
	// its inline codes.
	var (
		old   []rune
		oldNT []bool
	)
	for _, r := range runs {
		if r.Text == nil {
			continue
		}
		for _, c := range r.Text.Text {
			old = append(old, c)
			oldNT = append(oldNT, r.Text.NoTranslate)
		}
	}
	codes := codesOf(runs)

	// Reject overlapping or out-of-range edits, then build the edited text.
	cursor := 0
	for _, e := range edits {
		if e.Start < cursor || e.End < e.Start || e.End > len(old) {
			return runs
		}
		cursor = e.End
	}
	sent := edits
	edits, added := narrowTextEdits(old, codes, sent)
	newText := make([]rune, 0, len(old))
	newNT := make([]bool, 0, len(old))
	cursor = 0
	for i, e := range edits {
		newText = append(newText, old[cursor:e.Start]...)
		newNT = append(newNT, oldNT[cursor:e.Start]...)
		in := e
		if e.Start == e.End {
			in = sent[i]
		}
		flag := replacementNoTranslate(oldNT, in.Start, in.End)
		for _, c := range e.Replacement {
			newText = append(newText, c)
			newNT = append(newNT, flag)
		}
		cursor = e.End
	}
	newText = append(newText, old[cursor:]...)
	newNT = append(newNT, oldNT[cursor:]...)

	ix := newTextEditIndex(edits)
	// newPos is the place of a code in newText: behind the text added where it
	// stands, unless that text goes behind the code.
	behind := make([]int, len(codes))
	for j, at := range added {
		for i := at - 1; i >= 0 && codes[i].pos == edits[j].Start; i-- {
			behind[i] += ix.n[j]
		}
	}
	newPos := func(i int) int { return ix.mapPos(codes[i].pos) - behind[i] }

	// A placement inserts a code into newText at newPos; seq keeps the original
	// document order stable when several codes land on one position.
	type placement struct {
		newPos int
		seq    int
		run    Run
	}
	var places []placement

	// keptAt is the new position of a code that survives, -1 for one that does
	// not. The codes without another half come first, because a span is kept
	// around a code that survives.
	keptAt := make([]int, len(codes))
	keep := func(i, newPos int) {
		keptAt[i] = newPos
		places = append(places, placement{newPos, codes[i].runIdx, codes[i].run})
	}
	for i, c := range codes {
		keptAt[i] = -1
		if c.mate >= 0 || ix.strictlyInside(c.pos) && runDeletable(c.run) {
			continue // a half of a span, or a code that may go with its text
		}
		keep(i, newPos(i))
	}

	// Spans, in the order they close, so an inner one is resolved before the
	// span around it.
	for i, c := range codes {
		oi := c.mate
		if oi < 0 || oi > i {
			continue
		}
		op := codes[oi]
		newOpen, newClose := newPos(oi), newPos(i)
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

// seqCode is a run of a sequence that holds no text of its own: where it stands
// in the text, its index in the sequence, and the index of the other half of a
// paired code among the codes, -1 for a code without one.
type seqCode struct {
	pos    int
	runIdx int
	run    Run
	mate   int
}

// codesOf returns the codes of a run sequence, in order.
func codesOf(runs []Run) []seqCode {
	var codes []seqCode
	pos := 0
	openAt := map[string]int{}
	for i, r := range runs {
		if r.Text != nil {
			pos += utf8.RuneCountInString(r.Text.Text)
			continue
		}
		c := seqCode{pos: pos, runIdx: i, run: r, mate: -1}
		switch {
		case r.PcOpen != nil:
			openAt[r.PcOpen.ID] = len(codes)
		case r.PcClose != nil:
			if oi, ok := openAt[r.PcClose.ID]; ok {
				delete(openAt, r.PcClose.ID)
				c.mate, codes[oi].mate = oi, len(codes)
			}
		}
		codes = append(codes, c)
	}
	return codes
}

// holds reports whether the pair that codes[i] is a half of covers all of e's
// range.
func holds(codes []seqCode, i int, e TextEdit) bool {
	a, b := codes[i].pos, codes[codes[i].mate].pos
	return min(a, b) <= e.Start && e.End <= max(a, b)
}

// narrowTextEdits narrows each of the edits sent (NarrowTextEdit) and places
// the text that one only adds among the codes. added holds, for each edit that
// is an insertion, the index of the code the text goes in front of.
func narrowTextEdits(text []rune, codes []seqCode, sent []TextEdit) (edits []TextEdit, added map[int]int) {
	edits = make([]TextEdit, len(sent))
	lo := 0
	for i, e := range sent {
		n := NarrowTextEdit(text, e)
		if n.Start == n.End && e.Start < e.End {
			hi := len(text)
			if i+1 < len(sent) {
				hi = sent[i+1].Start
			}
			n = pastSpace(text, codes, n, e, lo, hi)
		}
		edits[i], lo = n, n.End
	}
	return edits, addedAt(codes, edits, sent)
}

// pastSpace moves the insertion n, which stands beside the space that a pair
// starts or ends with, over that space and out of the pair, when the pair does
// not hold sent, the edit n came from. The text reads the same: "a " added
// behind the space of " b" is " a" in front of it. n stays in [lo, hi].
func pastSpace(text []rune, codes []seqCode, n, sent TextEdit, lo, hi int) TextEdit {
	repl := []rune(n.Replacement)
	left, right := 0, 0 // the spaces n can move over
	for left < min(len(repl), n.Start-lo) && unicode.IsSpace(text[n.Start-1-left]) && text[n.Start-1-left] == repl[len(repl)-1-left] {
		left++
	}
	for right < min(len(repl), hi-n.Start) && unicode.IsSpace(text[n.Start+right]) && text[n.Start+right] == repl[right] {
		right++
	}
	start, end := n.Start, n.Start
	first := sort.Search(len(codes), func(i int) bool { return codes[i].pos >= n.Start-left })
	for i := first; i < len(codes) && codes[i].pos <= n.Start+right; i++ {
		m := codes[i].mate
		if m < 0 || holds(codes, i, sent) {
			continue
		}
		switch at := codes[i].pos; {
		case at < n.Start && codes[m].pos > n.Start:
			start = min(start, at)
		case at > n.Start && codes[m].pos < n.Start:
			end = max(end, at)
		}
	}
	switch {
	case start < n.Start:
		cut := len(repl) - (n.Start - start)
		return TextEdit{Start: start, End: start, Replacement: string(repl[cut:]) + string(repl[:cut])}
	case end > n.Start:
		cut := end - n.Start
		return TextEdit{Start: end, End: end, Replacement: string(repl[cut:]) + string(repl[:cut])}
	}
	return n
}

// addedAt returns, for each insertion among edits, the index of the code it
// goes in front of, by its place in edits. sent holds the edits as they were
// before NarrowTextEdit.
//
// The codes where the text is added keep their order, so one place among them
// has to put it into each pair that all of the sent range lies in, and beside
// every other pair that holds text. Where that leaves a choice, the text stands
// beside the words that were sent. An insertion that was sent as one goes in
// front of every code there.
func addedAt(codes []seqCode, edits, sent []TextEdit) map[int]int {
	out := map[int]int{}
	last := 0
	for j, e := range edits {
		if e.Start != e.End {
			continue
		}
		from := sort.Search(len(codes), func(i int) bool { return codes[i].pos >= e.Start })
		in := sent[j]
		at, limit := from, from
		if in.Start < in.End {
			for limit < len(codes) && codes[limit].pos == e.Start {
				limit++
			}
		}
		for i := at; i < limit; i++ {
			c := codes[i]
			if c.mate < 0 || codes[c.mate].pos == c.pos {
				continue // a code that holds no text
			}
			if opens := c.mate > i; opens == holds(codes, i, in) {
				at = i + 1
			} else {
				limit = i
			}
		}
		if e.Start == in.Start {
			at = max(at, limit)
		}
		last = max(last, at)
		out[j] = last
	}
	return out
}

// TextRunEdits returns the edits that ApplyTextEdits makes for edits, over the
// flattened text of runs, for RemapOverlays.
func TextRunEdits(runs []Run, edits []TextEdit) []RunEdit {
	text := []rune(SequenceText(runs))
	codes := codesOf(runs)
	width := make([]int, len(codes)+1) // the flattened width of codes[:i]
	for i, c := range codes {
		width[i+1] = width[i] + runFlatLen(c.run)
	}
	// An offset of the text in front of the codes that stand there, and behind
	// them.
	before := func(p int) int {
		return p + width[sort.Search(len(codes), func(i int) bool { return codes[i].pos >= p })]
	}
	after := func(p int) int {
		return p + width[sort.Search(len(codes), func(i int) bool { return codes[i].pos > p })]
	}
	narrow, added := narrowTextEdits(text, codes, edits)
	out := make([]RunEdit, len(edits))
	for i, e := range narrow {
		n := utf8.RuneCountInString(e.Replacement)
		at, ok := added[i]
		if !ok {
			out[i] = RunEdit{Start: after(e.Start), End: before(e.End), NewLen: n}
			continue
		}
		p := e.Start + width[at]
		out[i] = RunEdit{Start: p, End: p, NewLen: n}
		if s := edits[i]; s.Start < s.End {
			out[i].From, out[i].To = after(s.Start), before(s.End)
		}
	}
	return out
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
