// An edited WordprocessingML paragraph: which character of the paragraph as
// read each character of the edited text stands for. An edit joins the text
// runs it passes through, and one paragraph's runs can differ in color, size or
// language, so the writer matches the edited text to the text as read by
// position. Every character the edit kept keeps the properties of its source
// run, and new text takes those of the text it replaces.

package openxml

import (
	"slices"
	"unicode"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// editCode identifies an inline code. Two codes are the same code when they
// are of one kind, id and type and hold the same data.
type editCode struct {
	kind         byte
	id, typ, raw string
}

func editCodeOf(r model.Run) (editCode, bool) {
	switch {
	case r.Ph != nil:
		return editCode{'p', r.Ph.ID, r.Ph.Type, r.Ph.Data}, true
	case r.PcOpen != nil:
		return editCode{'o', r.PcOpen.ID, r.PcOpen.Type, r.PcOpen.Data}, true
	case r.PcClose != nil:
		return editCode{'c', r.PcClose.ID, r.PcClose.Type, r.PcClose.Data}, true
	}
	return editCode{}, false
}

// editToken is one element of a run sequence for the match: a word, any other
// single character, or a code. start and end count characters of the text.
type editToken struct {
	text       string
	code       editCode
	isCode     bool
	start, end int
}

// editLayout is a run sequence laid out for the match.
type editLayout struct {
	chars  []rune
	run    []int // for each character, the text run it is in, counting those with text
	seg    []int // for each character, the number of codes before it
	tokens []editToken
}

// layOutRuns lays out runs. It reports false for a sequence with a run that is
// neither text nor a code.
func layOutRuns(runs []model.Run) (editLayout, bool) {
	var t editLayout
	textRun, codes := 0, 0
	for _, r := range runs {
		if r.Ph != nil && r.Ph.SubType == subTypeFoundCode {
			// A pattern of the project makes a code of this text. In the
			// file it is text like any other.
			r = model.Run{Text: &model.TextRun{Text: r.Ph.Data}}
		}
		if r.Text == nil {
			c, ok := editCodeOf(r)
			if !ok {
				return editLayout{}, false
			}
			t.tokens = append(t.tokens, editToken{code: c, isCode: true, start: len(t.chars), end: len(t.chars)})
			codes++
			continue
		}
		if r.Text.Text == "" {
			continue
		}
		for _, c := range r.Text.Text {
			at := len(t.chars)
			t.chars = append(t.chars, c)
			t.run = append(t.run, textRun)
			t.seg = append(t.seg, codes)
			if n := len(t.tokens); n > 0 && isWordChar(c) && !t.tokens[n-1].isCode && isWordChar(t.chars[at-1]) {
				t.tokens[n-1].end = at + 1
				continue
			}
			t.tokens = append(t.tokens, editToken{start: at, end: at + 1})
		}
		textRun++
	}
	for i, k := range t.tokens {
		t.tokens[i].text = string(t.chars[k.start:k.end])
	}
	return t, true
}

// isWord reports whether the token i is a word.
func (t editLayout) isWord(i int) bool {
	return !t.tokens[i].isCode && isWordChar(t.chars[t.tokens[i].start])
}

func isWordChar(c rune) bool {
	return unicode.IsLetter(c) || unicode.IsDigit(c) || unicode.IsMark(c)
}

// editMatch pairs an edited text with the text as read.
type editMatch struct {
	read, edited editLayout
	// from holds, for each edited character, the character as read whose
	// source run it is written in: itself for a character the edit kept, the
	// first character replaced for new text in place of old, and a neighbor
	// for an insertion. The values never decrease.
	from  []int
	kept  []bool // for each edited character, whether it is that character
	fresh []bool // for each edited character, whether no run as read stands where it goes
	// dropped marks each code as read that the edited runs no longer hold, and
	// inDropped each character that stood inside a pair of them.
	dropped   []bool
	inDropped []bool
	addsCodes bool
	moved     [][2]int // see movedWords
}

// isIcon reports whether c is a private-use character. It is drawn by the font
// its run names, Wingdings for one, and that run has no use for other text.
func isIcon(c rune) bool { return unicode.Is(unicode.Co, c) }

// matchEdit pairs the edited runs with the runs as read: the codes first, then
// the words between them, and inside each stretch that differs, the characters its
// two sides start and end with. It reports false when no character as read can
// stand for the edited text, or a run is neither text nor a code.
func matchEdit(read, edited []model.Run) (editMatch, bool) {
	a, okA := layOutRuns(read)
	b, okB := layOutRuns(edited)
	if !okA || !okB || len(a.chars) == 0 {
		return editMatch{}, false
	}
	m := editMatch{read: a, edited: b, from: make([]int, len(b.chars)), kept: make([]bool, len(b.chars)), fresh: make([]bool, len(b.chars))}
	for i := range m.from {
		m.from[i] = -1
	}
	pairs := m.matchTokens()

	i0, j0 := 0, 0
	for i, j := range pairs {
		if j < 0 {
			continue
		}
		m.matchGap(i0, i, j0, j)
		for k := range a.tokens[i].end - a.tokens[i].start {
			m.keep(b.tokens[j].start+k, a.tokens[i].start+k)
		}
		i0, j0 = i+1, j+1
	}
	m.matchGap(i0, len(a.tokens), j0, len(b.tokens))
	m.placeInsertions()
	return m, true
}

// matchTokens returns for each token as read the edited token it is, or -1, and
// marks the codes the edit dropped.
func (m *editMatch) matchTokens() []int {
	a, b := m.read.tokens, m.edited.tokens
	codesOf := func(tokens []editToken) (at []int) {
		for i, t := range tokens {
			if t.isCode {
				at = append(at, i)
			}
		}
		return at
	}
	pairs := slices.Repeat([]int{-1}, len(a))
	codesA, codesB := codesOf(a), codesOf(b)
	for i, j := range format.MatchEdit(len(codesA), len(codesB), func(i, j int) bool {
		return a[codesA[i]].code == b[codesB[j]].code
	}) {
		if j >= 0 {
			pairs[codesA[i]] = codesB[j]
		}
	}
	m.markDropped(pairs)

	same := func(i, j int) bool {
		return !a[i].isCode && !b[j].isCode && a[i].text == b[j].text && !m.inDropped[a[i].start]
	}
	// match pairs the equal tokens of [i0, i1) and [j0, j1), between two codes,
	// and calls gap for each stretch of the two that is left.
	match := func(i0, i1, j0, j1 int, spaces bool, gap func(i0, i1, j0, j1 int)) {
		i, j := i0, j0
		for x, y := range format.MatchEdit(i1-i0, j1-j0, func(x, y int) bool {
			return same(i0+x, j0+y) && (spaces || !unicode.IsSpace(m.read.chars[a[i0+x].start]))
		}) {
			if y >= 0 {
				pairs[i0+x] = j0 + y
				gap(i, i0+x, j, j0+y)
				i, j = i0+x+1, j0+y+1
			}
		}
		gap(i, i1, j, j1)
	}
	wordsIn := func(t editLayout, from, to int) (n int) {
		for i := from; i < to; i++ {
			if t.isWord(i) {
				n++
			}
		}
		return n
	}
	// An edit leaves what is in front of it and behind it. Between two edits, a
	// space says nothing about what they kept, since most texts have one, unless
	// there are as many words around it as there were.
	words := func(i0, i1, j0, j1 int) {
		for ; i0 < i1 && j0 < j1 && same(i0, j0); i0, j0 = i0+1, j0+1 {
			pairs[i0] = j0
		}
		for ; i0 < i1 && j0 < j1 && same(i1-1, j1-1); i1, j1 = i1-1, j1-1 {
			pairs[i1-1] = j1 - 1
		}
		match(i0, i1, j0, j1, false, func(i0, i1, j0, j1 int) {
			if wordsIn(m.read, i0, i1) == wordsIn(m.edited, j0, j1) {
				match(i0, i1, j0, j1, true, func(int, int, int, int) {})
			}
		})
	}
	i0, j0 := 0, 0
	for _, i := range codesA {
		if j := pairs[i]; j >= 0 {
			words(i0, i, j0, j)
			i0, j0 = i+1, j+1
		}
	}
	words(i0, len(a), j0, len(b))
	m.moved = m.movedWords(pairs)
	return pairs
}

// movedWords returns the words that stand in both texts with other codes in front
// of them, as their first characters in the text as read and in the edited one.
// Such a word has no pair on either side, and no paired word is between its places.
func (m *editMatch) movedWords(pairs []int) [][2]int {
	type place struct {
		text  string
		after int // the number of paired words before it
	}
	removed, paired, n := map[place]int{}, map[int]bool{}, 0
	for i, t := range m.read.tokens {
		switch {
		case !m.read.isWord(i):
		case pairs[i] >= 0:
			n++
			paired[pairs[i]] = true
		default:
			removed[place{t.text, n}] = t.start
		}
	}
	n = 0
	var out [][2]int
	for j, t := range m.edited.tokens {
		if !m.edited.isWord(j) {
			continue
		}
		if paired[j] {
			n++
		} else if at, ok := removed[place{t.text, n}]; ok {
			out = append(out, [2]int{at, t.start})
		}
	}
	return out
}

// keepsMovedWords reports whether each of the moved words has the formatting it
// had: it moved over no code that formats text, and its run has the properties
// of the run it was in. props gives those of the run of a character as read.
func (m *editMatch) keepsMovedWords(props func(c int) string) bool {
	if len(m.moved) == 0 {
		return true
	}
	var formats []bool // for each code the edit kept, whether it formats text
	seg := make([]int, len(m.read.chars))
	for i, t := range m.read.tokens {
		if t.isCode && !m.dropped[i] {
			formats = append(formats, t.code.kind != 'p')
		}
		for c := t.start; c < t.end; c++ {
			seg[c] = len(formats)
		}
	}
	return !slices.ContainsFunc(m.moved, func(w [2]int) bool {
		was, is := seg[w[0]], m.edited.seg[w[1]]
		return m.fresh[w[1]] || m.inDropped[w[0]] ||
			slices.Contains(formats[min(was, is):max(was, is)], true) ||
			props(w[0]) != props(m.from[w[1]])
	})
}

func (m *editMatch) keep(edited, read int) {
	m.from[edited], m.kept[edited] = read, true
}

// markDropped records the codes the edit removed and added.
func (m *editMatch) markDropped(pairs []int) {
	m.dropped = make([]bool, len(m.read.tokens))
	m.inDropped = make([]bool, len(m.read.chars))
	codes, open := 0, map[string]int{}
	for i, t := range m.read.tokens {
		if !t.isCode {
			continue
		}
		if pairs[i] >= 0 {
			codes++
			continue
		}
		m.dropped[i] = true
		switch t.code.kind {
		case 'o':
			open[t.code.id] = t.start
		case 'c':
			if at, ok := open[t.code.id]; ok {
				for c := at; c < t.start; c++ {
					m.inDropped[c] = true
				}
			}
		}
	}
	for _, t := range m.edited.tokens {
		if t.isCode {
			codes--
		}
	}
	m.addsCodes = codes < 0
}

// matchGap pairs what stands between two matches: the read tokens [i0, i1) and
// the edited tokens [j0, j1).
func (m *editMatch) matchGap(i0, i1, j0, j1 int) {
	if i0 >= i1 || j0 >= j1 {
		return
	}
	r0, r1 := m.read.tokens[i0].start, m.read.tokens[i1-1].end
	e0, e1 := m.edited.tokens[j0].start, m.edited.tokens[j1-1].end
	for r0 < r1 && e0 < e1 && m.read.chars[r0] == m.edited.chars[e0] && !m.inDropped[r0] {
		m.keep(e0, r0)
		r0, e0 = r0+1, e0+1
	}
	for r0 < r1 && e0 < e1 && m.read.chars[r1-1] == m.edited.chars[e1-1] && !m.inDropped[r1-1] {
		r1, e1 = r1-1, e1-1
		m.keep(e1, r1)
	}
	if r0 == r1 {
		return
	}
	// New text stands in for the first character it replaces. An icon does not
	// serve, nor does a character whose formatting the edit removed.
	for c := r0; c < r1; c++ {
		if isIcon(m.read.chars[c]) || m.inDropped[c] {
			continue
		}
		for e := e0; e < e1; e++ {
			m.from[e] = c
		}
		return
	}
}

// placeInsertions gives each character that replaces nothing a neighbor: the
// character before it, or the one after it, where no code stands between them.
// With nothing but codes and icons beside it no run stands there: the character
// is fresh, and from holds a character near it.
func (m *editMatch) placeInsertions() {
	seg := m.edited.seg
	for e := range m.from {
		if m.from[e] >= 0 {
			continue
		}
		if e > 0 && seg[e-1] == seg[e] && (m.fresh[e-1] || !isIcon(m.read.chars[m.from[e-1]])) {
			m.from[e], m.fresh[e] = m.from[e-1], m.fresh[e-1]
			continue
		}
		next := e
		for next < len(m.from) && m.from[next] < 0 && seg[next] == seg[e] {
			next++
		}
		switch {
		case next < len(m.from) && seg[next] == seg[e] && !isIcon(m.read.chars[m.from[next]]):
			m.from[e] = m.from[next]
		case e > 0:
			m.from[e], m.fresh[e] = m.from[e-1], true
		default:
			m.from[e], m.fresh[e] = 0, true
		}
	}
}

// splitRuns returns the edited runs with every text run split where the source
// run its characters are written in changes, and for each text run that source
// text run, counting those with text.
func (m *editMatch) splitRuns(edited []model.Run) ([]model.Run, []int) {
	var out []model.Run
	var source []int
	at := 0
	for _, r := range edited {
		if r.Text == nil || r.Text.Text == "" {
			out = append(out, r)
			continue
		}
		text := []rune(r.Text.Text)
		for i := 0; i < len(text); {
			run := m.read.run[m.from[at+i]]
			j := i + 1
			for j < len(text) && m.read.run[m.from[at+j]] == run {
				j++
			}
			piece := *r.Text
			piece.Text = string(text[i:j])
			out = append(out, model.Run{Text: &piece})
			source = append(source, run)
			i = j
		}
		at += len(text)
	}
	return out, source
}

// writesSource reports whether the writer renders the block's source rather
// than a translation of it.
func (w *Writer) writesSource(block *model.Block) bool {
	return w.fromSource || w.Locale.IsEmpty() ||
		!block.HasTarget(w.Locale) || len(block.TargetRuns(w.Locale)) == 0
}

// matchBlockEdit pairs the source of an edited block with the source as read.
// It reports false for a block no edit changed, for one the writer writes a
// translation of, and for one whose source as read is unknown.
func (w *Writer) matchBlockEdit(block *model.Block) (editMatch, bool) {
	if !w.writesSource(block) || sourceRunsAsRead(block) {
		return editMatch{}, false
	}
	read, ok := w.sourceAsRead(block)
	if !ok {
		return editMatch{}, false
	}
	return matchEdit(read, format.AuthoritativeRuns(block))
}

// pickRuns returns the value each text run takes from its source run, and other
// for a text run without one. It returns nil when values does not hold one value
// for each of the n text runs as read.
func pickRuns[T any](values []T, source []int, n int, other T) []T {
	if len(values) != n || n == 0 {
		return nil
	}
	out := make([]T, len(source))
	for i, s := range source {
		out[i] = other
		if s >= 0 {
			out[i] = values[s]
		}
	}
	return out
}
