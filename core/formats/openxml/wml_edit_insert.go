// Text an edit adds where a paragraph has no run for it: behind a bold word or
// a bookmark that ends the paragraph, in front of one that starts it, or between
// two codes. The text gets a run of its own, with the properties of the nearest
// text that has the same formatting codes around it.

package openxml

import (
	"encoding/xml"
	"regexp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/xmlesc"
)

// wmlNode is an element of a paragraph that stands for a code: a tab, a
// bookmark, a field character, a drawing.
type wmlNode struct {
	key              string // the local names of the element and of its attributes, with their values
	start, end       int
	runStart, runEnd int // the run around it, or -1
}

var fldCharTypeRE = regexp.MustCompile(`fldCharType=["'](begin|separate|end)`)

func wmlNodeKey(t xml.StartElement) string {
	attrs := make([]string, 0, len(t.Attr))
	for _, a := range t.Attr {
		attrs = append(attrs, a.Name.Local+"="+a.Value)
	}
	slices.Sort(attrs)
	return t.Name.Local + " " + strings.Join(attrs, " ")
}

// wmlPlace is the piece of a paragraph's bytes one token of the text stands for.
type wmlPlace struct {
	start, end       int
	runStart, runEnd int // the run around it, or -1
	known            bool
}

// newRuns returns the splices that add a run for each stretch of text no run of
// the paragraph can take (editMatch.fresh).
func (m *editMatch) newRuns(span []byte, l wmlLayout, texts []wmlSourceText) ([]splice, error) {
	if !slices.Contains(m.fresh, true) {
		return nil, nil
	}
	places := m.tokenPlaces(l, texts)
	var out []splice
	for e := 0; e < len(m.fresh); {
		if !m.fresh[e] {
			e++
			continue
		}
		start := e
		for e < len(m.fresh) && m.fresh[e] && m.edited.seg[e] == m.edited.seg[start] {
			e++
		}
		s, ok := m.newRun(span, l, texts, places, m.tokenBehind(start, e), string(m.edited.chars[start:e]))
		if !ok {
			return nil, errEditHasNoRoom
		}
		out = append(out, s)
	}
	return out, nil
}

// holdsIcon reports whether the run that starts at runStart holds an icon, whose
// font would draw the text beside it.
func holdsIcon(l wmlLayout, texts []wmlSourceText, runStart int) bool {
	return slices.ContainsFunc(l.nodes, func(n wmlNode) bool {
		return n.runStart == runStart && strings.HasPrefix(n.key, "sym ")
	}) || slices.ContainsFunc(texts, func(t wmlSourceText) bool {
		return t.runStart == runStart && slices.ContainsFunc(t.chars, isIcon)
	})
}

// tokenBehind returns the token as read that the fresh characters [start, end)
// go in front of: the icon behind them, the token behind the icon in front of
// them, or the one behind the last code in front of them.
func (m *editMatch) tokenBehind(start, end int) int {
	seg := m.edited.seg[start]
	holds := func(e int) int {
		c := m.from[e]
		return slices.IndexFunc(m.read.tokens, func(t editToken) bool { return !t.isCode && c < t.end })
	}
	if start > 0 && m.edited.seg[start-1] == seg {
		return holds(start-1) + 1
	}
	if end < len(m.fresh) && m.edited.seg[end] == seg {
		return holds(end)
	}
	at := 0
	for kept := 0; kept < seg; at++ {
		if m.read.tokens[at].isCode && !m.dropped[at] {
			kept++
		}
	}
	return at
}

// newRun returns the splice that adds text in front of the token at.
func (m *editMatch) newRun(span []byte, l wmlLayout, texts []wmlSourceText, places []wmlPlace, at int, text string) (splice, bool) {
	if m.inField(at) {
		return splice{}, false
	}
	isPlace := func(t editToken) bool { return !t.isCode || t.code.kind == 'p' }
	before, after := at-1, at
	for before >= 0 && !isPlace(m.read.tokens[before]) {
		before--
	}
	for after < len(m.read.tokens) && !isPlace(m.read.tokens[after]) {
		after++
	}
	prev, next := wmlPlace{runEnd: -1}, wmlPlace{runEnd: -1}
	if before >= 0 {
		prev = places[before]
	}
	if after < len(places) {
		next = places[after]
	}
	if prev.known && next.known && prev.start == next.start {
		return splice{}, false // two icons of one <w:t>
	}
	if prev.known && next.known && prev.runEnd >= 0 && prev.runEnd == next.runEnd {
		// Between two objects of one run. The run has one formatting, so the
		// text goes into it.
		tag := "<" + wmlPrefix(span[prev.runStart:]) + "t"
		return splice{prev.end, prev.end, textElement(tag, text)}, !holdsIcon(l, texts, prev.runStart)
	}
	pos, ok := m.behind(prev, l, before+1, at)
	if !ok {
		pos, ok = m.inFrontOf(next, l, at, after)
	}
	if !ok {
		return splice{}, false
	}
	run, ok := m.runFor(span, texts, at, text)
	return splice{pos, pos, run}, ok
}

// inField reports whether the token at stands in a complex field where the block
// holds none of the field's text: in its instruction, or in a result such as a
// page number, which the reader leaves out and Word replaces.
func (m *editMatch) inField(at int) bool {
	type field struct {
		instruction, text, holdsAt bool
	}
	var open []field
	for i := range len(m.read.tokens) + 1 {
		if i == at {
			for k := range open {
				if open[k].instruction {
					return true
				}
				open[k].holdsAt = true
			}
		}
		if i == len(m.read.tokens) {
			break
		}
		t := m.read.tokens[i]
		if !t.isCode {
			for k := range open {
				open[k].text = true
			}
		}
		for _, kind := range fldCharTypeRE.FindAllStringSubmatch(t.code.raw, -1) {
			switch n := len(open); {
			case kind[1] == "begin":
				open = append(open, field{instruction: true})
			case n == 0:
			case kind[1] == "separate":
				open[n-1].instruction = false
			default:
				if open[n-1].holdsAt && !open[n-1].text {
					return true
				}
				open = open[:n-1]
			}
		}
	}
	return false
}

// behind returns the place outside every run after prev, with the codes of the
// tokens [from, to) between them. It reports false when a link or another
// wrapper starts there.
func (m *editMatch) behind(prev wmlPlace, l wmlLayout, from, to int) (int, bool) {
	if !prev.known {
		return 0, false
	}
	pos := max(prev.end, prev.runEnd)
	for i := from; i < to; i++ {
		c := m.read.tokens[i].code
		if !isWMLWrapperType(c.typ) {
			continue
		}
		w, ok := m.wrapperOf(l, i)
		if c.kind != 'c' || !ok {
			return 0, false
		}
		pos = w.end
	}
	return pos, true
}

// inFrontOf returns the place outside every run before next, with the codes of
// the tokens [from, to) between them. It reports false when a link or another
// wrapper ends there.
func (m *editMatch) inFrontOf(next wmlPlace, l wmlLayout, from, to int) (int, bool) {
	if !next.known {
		return 0, false
	}
	pos := next.start
	if next.runStart >= 0 {
		pos = next.runStart
	}
	for i := to - 1; i >= from; i-- {
		c := m.read.tokens[i].code
		if !isWMLWrapperType(c.typ) {
			continue
		}
		w, ok := m.wrapperOf(l, i)
		if c.kind != 'o' || !ok {
			return 0, false
		}
		pos = w.start
	}
	return pos, true
}

// wrapperOf returns the element that the code of the token i opens or closes.
func (m *editMatch) wrapperOf(l wmlLayout, i int) (wmlWrapper, bool) {
	id, n, found, opened := m.read.tokens[i].code.id, 0, -1, 0
	for k, t := range m.read.tokens {
		if t.code.kind != 'o' || !isWMLWrapperType(t.code.typ) {
			continue
		}
		if t.code.id == id && k <= i {
			found, opened = n, opened+1
		}
		n++
	}
	if found < 0 || opened > 1 || n != len(l.wrappers) {
		return wmlWrapper{}, false
	}
	return l.wrappers[found], true
}

// tokenPlaces returns where each word and each object of the text as read is in
// the bytes. The objects between two words are known when the elements there
// are the ones their codes hold, in the same order.
func (m *editMatch) tokenPlaces(l wmlLayout, texts []wmlSourceText) []wmlPlace {
	places := make([]wmlPlace, len(m.read.tokens))
	node, from := 0, 0
	var objects []int
	place := func(to int) {
		var in []wmlNode
		for ; node < len(l.nodes) && l.nodes[node].start < to; node++ {
			if l.nodes[node].start >= from {
				in = append(in, l.nodes[node])
			}
		}
		m.placeObjects(places, objects, in)
		objects = objects[:0]
	}
	for i, t := range m.read.tokens {
		if t.isCode {
			if t.code.kind == 'p' {
				objects = append(objects, i)
			}
			continue
		}
		first, last := textAt(texts, t.start), textAt(texts, t.end-1)
		place(first.open)
		places[i] = wmlPlace{start: first.open, end: last.close, runStart: first.runStart, runEnd: last.runEnd, known: true}
		from = last.close
	}
	place(1 << 62)
	return places
}

// placeObjects sets the places of the objects, the tokens whose codes stand
// between two words, from the elements there.
func (m *editMatch) placeObjects(places []wmlPlace, objects []int, nodes []wmlNode) {
	var want []string
	var of []int
	for _, i := range objects {
		raw := drawingMarkerRE.ReplaceAllString(m.read.tokens[i].code.raw, "")
		l, ok := layOutWMLParagraph([]byte("<w:p>" + raw + "</w:p>"))
		if !ok {
			return
		}
		for _, n := range l.nodes {
			want, of = append(want, n.key), append(of, i)
		}
	}
	nodes = slices.DeleteFunc(nodes, func(n wmlNode) bool { return !slices.Contains(want, n.key) })
	if !slices.EqualFunc(nodes, want, func(n wmlNode, key string) bool { return n.key == key }) {
		return
	}
	for k, n := range nodes {
		p := &places[of[k]]
		if !p.known {
			*p = wmlPlace{start: n.start, runStart: n.runStart, known: true}
		}
		if n.end > p.end { // and not inside the element before it
			p.end, p.runEnd = n.end, n.runEnd
		}
	}
}

// runFor returns a run with text in it, for a place in front of the token at. Its
// properties are those of the nearest text with the same codes around it, first
// the text before. With no such text they are those of the nearest text without
// what its other codes stand for, and beside an icon alone those of the icon
// without its font.
func (m *editMatch) runFor(span []byte, texts []wmlSourceText, at int, text string) (string, bool) {
	open, want := m.openCodes(at)
	best, icon, exact := -1, -1, false
	look := func(i int) {
		t := m.read.tokens[i]
		switch {
		case t.isCode || slices.ContainsFunc(want, func(c editCode) bool { return !slices.Contains(open[i], c) }):
		case isIcon(m.read.chars[t.start]):
			if icon < 0 {
				icon = i
			}
		default:
			if exact = len(open[i]) == len(want); exact || best < 0 {
				best = i
			}
		}
	}
	for i := at - 1; i >= 0 && !exact; i-- {
		look(i)
	}
	for i := at; i < len(m.read.tokens) && !exact; i++ {
		look(i)
	}
	onlyIcon := best < 0
	if onlyIcon {
		best = icon
	}
	if best < 0 {
		return "", false
	}
	source := textAt(texts, m.read.tokens[best].start)
	props := string(span[source.propsStart:source.propsEnd])
	for _, code := range open[best] {
		if slices.Contains(want, code) {
			continue
		}
		names, ok := wmlPropsOfCode[code.typ]
		if !ok {
			return "", false
		}
		if props, ok = withoutProps(props, names); !ok {
			return "", false
		}
	}
	if onlyIcon {
		var ok bool
		if props, ok = withoutProps(props, []string{"rFonts"}); !ok {
			return "", false
		}
	}
	prefix := wmlPrefix(span[source.open:])
	return "<" + prefix + "r>" + props + textElement("<"+prefix+"t", text) + "</" + prefix + "r>", true
}

// openCodes returns the paired codes that are open in front of each token, and
// those of them that the edit kept in front of the token at. The codes are without
// their ids, since two bold words have the same formatting.
func (m *editMatch) openCodes(at int) (open [][]editCode, kept []editCode) {
	type opened struct {
		id      string
		dropped bool
	}
	var ids []opened
	var codes []editCode
	open = make([][]editCode, len(m.read.tokens))
	for i := range len(m.read.tokens) + 1 {
		if i == at {
			for k, c := range codes {
				if !ids[k].dropped {
					kept = append(kept, c)
				}
			}
		}
		if i == len(m.read.tokens) {
			break
		}
		open[i] = codes
		switch c := m.read.tokens[i].code; c.kind {
		case 'o':
			ids = append(ids, opened{c.id, m.dropped[i]})
			c.id = ""
			codes = append(slices.Clip(codes), c)
		case 'c':
			if k := slices.IndexFunc(ids, func(o opened) bool { return o.id == c.id }); k >= 0 {
				ids, codes = slices.Delete(ids, k, k+1), slices.Delete(slices.Clone(codes), k, k+1)
			}
		}
	}
	return open, kept
}

// wmlPropsOfCode names the run properties a paired code stands for. The runs of
// a link are drawn by a character style, a color and an underline.
var wmlPropsOfCode = map[string][]string{
	TypeBold:          {"b", "bCs"},
	TypeItalic:        {"i", "iCs"},
	TypeUnderline:     {"u"},
	TypeStrikethrough: {"strike", "dstrike"},
	TypeSuperscript:   {"vertAlign"},
	TypeSubscript:     {"vertAlign"},
	TypeHyperlink:     {"rStyle", "color", "u"},
	TypeSmartTag:      nil,
	TypeSDT:           nil,
}

// withoutProps returns an <w:rPr> element without the properties named.
func withoutProps(props string, names []string) (string, bool) {
	if props == "" || len(names) == 0 {
		return props, true
	}
	d := newRawDecoderString(props)
	if _, err := d.Token(); err != nil {
		return "", false
	}
	var splices []splice
	for {
		tok, err := d.Token()
		if err != nil {
			return "", false
		}
		if _, ok := tok.(xml.EndElement); ok {
			out, ok := applySplices([]byte(props), splices)
			return out, ok
		}
		t, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		start := int(d.Offset())
		if err := skipElement(d); err != nil {
			return "", false
		}
		if slices.Contains(names, t.Name.Local) {
			splices = append(splices, splice{start, int(d.EndOffset()), ""})
		}
	}
}

// wmlPrefix returns the namespace prefix of the tag at the start of span, with
// its colon.
func wmlPrefix(span []byte) string {
	name := string(span[1 : 1+slices.IndexFunc(span[1:], func(c byte) bool { return strings.IndexByte(xmlWhitespace+"/>", c) >= 0 })])
	if i := strings.IndexByte(name, ':'); i >= 0 {
		return name[:i+1]
	}
	return ""
}

// textElement returns the element that tag, a start tag without its end, opens
// around text.
func textElement(tag, text string) string {
	return spacePreservingTag(tag+">", text) + xmlesc.Text(text) + "</" + tag[1:] + ">"
}

// withoutNewRuns returns the match without the text that newRuns writes.
func (m editMatch) withoutNewRuns() editMatch {
	if !slices.Contains(m.fresh, true) {
		return m
	}
	out := m
	out.edited = editLayout{tokens: m.edited.tokens}
	out.from, out.kept, out.fresh = nil, nil, nil
	for e, fresh := range m.fresh {
		if fresh {
			continue
		}
		out.edited.chars = append(out.edited.chars, m.edited.chars[e])
		out.edited.seg = append(out.edited.seg, m.edited.seg[e])
		out.from = append(out.from, m.from[e])
		out.kept = append(out.kept, m.kept[e])
	}
	return out
}
