// An edit written into the bytes a stretch of a WordprocessingML part was read
// from. The new text goes into the source's own <w:t> elements, and everything
// around it stays as the source wrote it: the properties of every run, the
// split into runs, a drawing and the markup inside it.

package openxml

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/xmlesc"
)

// splice replaces the bytes [start, end) with text.
type splice struct {
	start, end int
	text       string
}

// applySplices returns data with the splices made. They may come in any order.
// One that lies inside another is left out, since the outer one replaces its
// place too, unless it adds text. It reports false for that and for two that
// overlap in any other way.
func applySplices(data []byte, splices []splice) (string, bool) {
	slices.SortStableFunc(splices, func(a, b splice) int {
		if a.start != b.start {
			return a.start - b.start
		}
		if aAdds, bAdds := a.start == a.end, b.start == b.end; aAdds != bAdds {
			if aAdds {
				return -1
			}
			return 1
		}
		return b.end - a.end
	})
	var out strings.Builder
	at := 0
	for _, s := range splices {
		if s.end <= at && s.start < at && s.start < s.end {
			continue
		}
		if s.start < at {
			return "", false
		}
		out.Write(data[at:s.start])
		out.WriteString(s.text)
		at = s.end
	}
	out.Write(data[at:])
	return out.String(), true
}

// wmlSite is one place in a region's bytes that a block can be read from.
type wmlSite struct {
	kind       wmlSiteKind
	start, end int    // the <w:p>, the content of the <t>, or the attribute's value
	text       string // the text of a <t> or an attribute
	fallback   int    // the index of the mc:Fallback around it, or -1
}

type wmlSiteKind byte

const (
	wmlParagraphSite wmlSiteKind = iota // a <w:p>, in the body or in a text box
	wmlTextSite                         // a <t> outside the runs of a <w:p>: an <a:t>, an <m:t>
	wmlAttrSite                         // an attribute that holds text, such as a drawing's name
)

// wmlFallback is an mc:Fallback element, the copy of a drawing for programs
// that cannot show the first form. The reader takes no text from it.
type wmlFallback struct {
	start, end int
	first      int // the index of the first site of its mc:AlternateContent
	own, after int // the sites inside it are [own, after)
}

// wmlSites lists the places of a region's bytes in document order, and the
// fallback copies among them. It reports false for bytes it cannot walk to the
// end.
func wmlSites(region []byte) ([]wmlSite, []wmlFallback, bool) {
	d := newRawDecoder(region)
	type level struct {
		name     string
		site     int  // the site the element is, or -1
		inPara   bool // the text of a run in it belongs to a <w:p>
		first    int  // for an AlternateContent, the index of its first site
		fallback int  // the fallback the element is, or -1
	}
	var sites []wmlSite
	var fallbacks []wmlFallback
	var stack []level
	inFallback := -1
	add := func(s wmlSite) {
		s.fallback = inFallback
		sites = append(sites, s)
	}
	for {
		tok, err := d.Token()
		if err != nil {
			return sites, fallbacks, len(stack) == 0 && len(sites) > 0
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			var parent level
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			l := level{name: name, site: -1, fallback: -1, first: len(sites)}
			switch {
			case name == "p" && isWMLPrefixed(t):
				l.site, l.inPara = len(sites), true
				add(wmlSite{kind: wmlParagraphSite, start: int(d.Offset())})
			case name == "t" && !(parent.name == "r" && parent.inPara):
				start := int(d.EndOffset())
				if raw := d.Raw(); len(raw) >= 2 && raw[len(raw)-2] == '/' {
					break
				}
				text, err := readCharData(d)
				if err != nil {
					return nil, nil, false
				}
				add(wmlSite{kind: wmlTextSite, start: start, end: int(d.Offset()), text: text})
				continue
			case name == "Fallback" && inFallback < 0:
				l.fallback = len(fallbacks)
				inFallback = l.fallback
				fallbacks = append(fallbacks, wmlFallback{start: int(d.Offset()), first: parent.first, own: len(sites)})
			default:
				l.inPara = parent.inPara && wmlTextContainers[name]
				for _, a := range attrSites(t, d.Raw(), int(d.Offset())) {
					add(a)
				}
			}
			stack = append(stack, l)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, nil, false
			}
			l := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if l.site >= 0 {
				sites[l.site].end = int(d.EndOffset())
			}
			if l.fallback >= 0 {
				fallbacks[l.fallback].end, fallbacks[l.fallback].after = int(d.EndOffset()), len(sites)
				inFallback = -1
			}
		}
	}
}

// attrSites lists the attributes of a start tag that a block can be read from.
// raw is the tag, which starts at the offset at.
func attrSites(t xml.StartElement, raw []byte, at int) []wmlSite {
	var names []string
	switch {
	case isDrawingPropertyElement(t):
		names = []string{"name", "descr", "title"}
	case t.Name.Local == "textpath":
		names = []string{"string"}
	default:
		return nil
	}
	var out []wmlSite
	for _, a := range t.Attr {
		if a.Name.Space != "" || !slices.Contains(names, a.Name.Local) || strings.TrimSpace(a.Value) == "" {
			continue
		}
		if start, end, ok := attrValueSpan(raw, a.Name.Local); ok {
			out = append(out, wmlSite{kind: wmlAttrSite, start: at + start, end: at + end, text: a.Value})
		}
	}
	return out
}

// attrValueSpan returns where the value of the attribute name sits in a start
// tag, without its quotes.
func attrValueSpan(tag []byte, name string) (start, end int, ok bool) {
	i := bytes.IndexAny(tag, " \t\r\n")
	for i >= 0 && i < len(tag) {
		eq := bytes.IndexByte(tag[i:], '=')
		if eq < 0 {
			return 0, 0, false
		}
		q := i + eq + 1
		for q < len(tag) && strings.IndexByte(xmlWhitespace, tag[q]) >= 0 {
			q++
		}
		if q >= len(tag) {
			return 0, 0, false
		}
		n := bytes.IndexByte(tag[q+1:], tag[q])
		if n < 0 {
			return 0, 0, false
		}
		if string(bytes.TrimSpace(tag[i:i+eq])) == name {
			return q + 1, q + 1 + n, true
		}
		i = q + 1 + n + 1
	}
	return 0, 0, false
}

// regionBlocks lists the blocks a region holds in document order: those its
// skeleton refers to, and after each one those the drawings in it hold. A block
// is listed once, whatever the markers in the codes say.
func (w *Writer) regionBlocks(refs []string) []*model.Block {
	var out []*model.Block
	listed := map[string]bool{}
	var list func(refs []string)
	list = func(refs []string) {
		for _, ref := range refs {
			b := w.blocks[ref]
			if b == nil || listed[ref] {
				continue
			}
			listed[ref] = true
			out = append(out, b)
			for _, r := range format.AuthoritativeRuns(b) {
				if r.Ph == nil {
					continue
				}
				var held []string
				for _, m := range drawingMarkerRE.FindAllStringSubmatch(r.Ph.Data, -1) {
					held = append(held, m[2])
				}
				list(held)
			}
		}
	}
	list(refs)
	return out
}

// The reasons patchRegion refuses an edit of a Word paragraph.
var (
	errEditNotPlaced         = errors.New("kapi cannot tell which text of the file this paragraph is; change it in Word")
	errEditMovesCodes        = errors.New("the edit adds, moves or removes formatting, or an object such as a picture or a line break; edit only the words beside it, or change this paragraph in Word")
	errEditBesideTranslation = errors.New("a drawing or a field holds this change and a translation; write the change first, then translate")
	errEditHasNoRoom         = errors.New("kapi cannot add text at this place of the paragraph; add it in Word")
)

// patchRegion writes the edits of a region's blocks into the bytes the region
// was read from. When an edit does more than change text, or its place in the
// bytes is not certain, it returns the block of that edit and the reason.
func (w *Writer) patchRegion(region []byte, refs []string) (string, *model.Block, error) {
	blocks := w.regionBlocks(refs)
	edits := map[int]editMatch{}
	var last *model.Block
	for i, b := range blocks {
		if !w.changed[b.ID] || sourceRunsAsRead(b) {
			continue // unchanged, or changed only by a block it holds
		}
		m, ok := w.matchBlockEdit(b)
		if !ok {
			return "", b, errEditNotPlaced
		}
		edits[i], last = m, b
	}
	sites, fallbacks, ok := wmlSites(region)
	if !ok {
		return "", last, errEditNotPlaced
	}
	places, ok := w.placeBlocks(blocks, sites, region)
	if !ok {
		return "", last, errEditNotPlaced
	}
	var splices []splice
	for i, b := range blocks {
		m, edited := edits[i]
		if !edited {
			continue
		}
		if places[i] < 0 {
			return "", b, errEditNotPlaced
		}
		own, err := siteSplices(region, sites[places[i]], m)
		if err != nil {
			return "", b, err
		}
		splices = append(splices, own...)
		for _, f := range fallbacks {
			if f.first <= places[i] && places[i] < f.own {
				splices = append(splices, fallbackSplices(region, sites, f, places[i], m)...)
			}
		}
	}
	out, ok := applySplices(region, splices)
	if !ok {
		return "", last, errEditNotPlaced
	}
	return out, nil, nil
}

// placeBlocks returns for each block the index of the site it was read from.
// The reader leaves places out (an empty paragraph, a hidden one), so the
// blocks are a selection of the sites in order. A block has the value -1 when
// two selections put it in different places. It reports false when there is no
// selection.
func (w *Writer) placeBlocks(blocks []*model.Block, sites []wmlSite, region []byte) ([]int, bool) {
	chars := make([][]rune, len(blocks))
	for i, b := range blocks {
		read, ok := w.sourceAsRead(b)
		if !ok {
			return nil, false
		}
		laidOut, ok := layOutRuns(read)
		if !ok {
			return nil, false
		}
		chars[i] = laidOut.chars
	}
	texts := make([][]wmlSourceText, len(sites))
	holds := func(block, i int) bool {
		b, s := blocks[block], sites[i]
		if s.fallback >= 0 {
			return false
		}
		if s.kind != wmlParagraphSite {
			return (b.Type == "property" || b.Type == ommlNorBlockType) && s.text == string(chars[block])
		}
		if b.Type != "paragraph" {
			return false
		}
		if texts[i] == nil {
			l, ok := layOutWMLParagraph(region[s.start:s.end])
			if !ok || l.texts == nil {
				l.texts = []wmlSourceText{}
			}
			texts[i] = l.texts
		}
		_, ok := textsOfBlock(texts[i], chars[block])
		return ok
	}
	first := make([]int, len(blocks))
	at := 0
	for i := range blocks {
		for at < len(sites) && !holds(i, at) {
			at++
		}
		if at == len(sites) {
			return nil, false
		}
		first[i] = at
		at++
	}
	at = len(sites) - 1
	for i := range slices.Backward(blocks) {
		for !holds(i, at) {
			at--
		}
		if at != first[i] {
			first[i] = -1
		}
		at--
	}
	return first, true
}

// siteSplices writes the edit m of a block into the site it was read from.
func siteSplices(region []byte, s wmlSite, m editMatch) ([]splice, error) {
	switch s.kind {
	case wmlParagraphSite:
		out, err := paragraphSplices(region[s.start:s.end], m)
		for i := range out {
			out[i].start += s.start
			out[i].end += s.start
		}
		return out, err
	case wmlAttrSite:
		value := xmlesc.AttrExact(string(m.edited.chars))
		if region[s.start-1] == '\'' {
			value = strings.ReplaceAll(value, "'", "&apos;")
		}
		return []splice{{s.start, s.end, value}}, nil
	default:
		chars, at, ok := placeChars(region, s.start, s.end)
		if !ok || !slices.Equal(chars, m.read.chars) {
			return nil, errEditNotPlaced
		}
		t := wmlSourceText{chars: chars, at: at}
		content, _, _ := t.edited(region, m, 0, func(int) bool { return true })
		return []splice{{s.start, s.end, content}}, nil
	}
}

// fallbackSplices writes the edit m of the block at a site into the copy of it
// that the fallback f holds: the paragraph with the same text and the same
// place among the paragraphs. With no such paragraph the fallback goes, since
// it would show the text from before the edit.
func fallbackSplices(region []byte, sites []wmlSite, f wmlFallback, site int, m editMatch) []splice {
	drop := []splice{{f.start, f.end, ""}}
	s := sites[site]
	if s.kind != wmlParagraphSite {
		if bytes.Contains(region[f.start:f.end], region[s.start:s.end]) {
			return drop
		}
		return nil
	}
	paragraphs := func(from, to int) (out []int) {
		for i := from; i < to; i++ {
			if sites[i].kind == wmlParagraphSite {
				out = append(out, i)
			}
		}
		return out
	}
	shown, copies := paragraphs(f.first, f.own), paragraphs(f.own, f.after)
	n := slices.Index(shown, site)
	if n < 0 || len(shown) != len(copies) {
		return drop
	}
	out, err := siteSplices(region, sites[copies[n]], m)
	if err != nil {
		return drop
	}
	return out
}

// wmlTextContainers names the elements of a paragraph whose text belongs to
// the paragraph. Text inside anything else, a drawing among them, is another
// block's or none.
var wmlTextContainers = map[string]bool{
	"p": true, "r": true, "hyperlink": true, "smartTag": true, "sdt": true, "sdtContent": true, "fldSimple": true,
}

// wmlSourceText is one <w:t> of a paragraph's bytes, with where its start tag,
// its content and its end tag sit, and where the content's characters start.
type wmlSourceText struct {
	open, start, end, close int
	chars                   []rune
	at                      []int // for each character its offset, then the end of the content; nil for a CDATA section
	alone                   bool  // the only child of its run besides <w:rPr>
	runStart, runEnd        int
	propsStart, propsEnd    int // the <w:rPr> of its run
	first                   int // the number of characters of the block's text before it
}

// wmlWrapper is an element around runs of a paragraph that a paired code stands
// for.
type wmlWrapper struct{ start, end int }

// wmlLayout lists what a paragraph's bytes hold, each in the order it starts:
// the <w:t> elements, the elements around runs, and the elements that stand for
// codes.
type wmlLayout struct {
	texts    []wmlSourceText
	wrappers []wmlWrapper
	nodes    []wmlNode
}

// holdsOnly reports whether the wrapper w holds no text but some of texts, and no
// element that stands for something: a bookmark, the end of a comment's range,
// hidden words.
func (l wmlLayout) holdsOnly(w wmlWrapper, texts []wmlSourceText) bool {
	return !slices.ContainsFunc(l.nodes, func(n wmlNode) bool {
		name, _, _ := strings.Cut(n.key, " ")
		return w.start <= n.start && n.start < w.end && !wmlWrapperOwn[name]
	}) && !slices.ContainsFunc(l.texts, func(t wmlSourceText) bool {
		return w.start <= t.open && t.open < w.end &&
			!slices.ContainsFunc(texts, func(own wmlSourceText) bool { return own.open == t.open })
	})
}

// wmlWrapperOwn names the elements that go with a wrapper: its properties, and
// the marks of the spelling checker.
var wmlWrapperOwn = map[string]bool{"sdtPr": true, "sdtEndPr": true, "smartTagPr": true, "proofErr": true}

// layOutWMLParagraph lays out a paragraph's bytes. It reports false for bytes it
// cannot place character by character.
func layOutWMLParagraph(span []byte) (l wmlLayout, ok bool) {
	d := newRawDecoder(span)
	type level struct {
		name     string
		start    int
		children int // the children of a run besides <w:rPr>
		texts    int // the number of texts before the element
		nodes    int // the number of nodes before the element
		wrapper  int // the wrapper the element is, or -1

		propsStart, propsEnd int // the <w:rPr> of a run
	}
	var stack []level
	texts, wrappers, nodes := l.texts, l.wrappers, l.nodes
	for {
		tok, err := d.Token()
		if err != nil {
			return wmlLayout{texts, wrappers, nodes}, len(stack) == 0
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			l := level{name: name, start: int(d.Offset()), texts: len(texts), nodes: len(nodes), wrapper: -1}
			if len(stack) == 0 {
				if name != "p" {
					return wmlLayout{}, false
				}
				stack = append(stack, l)
				continue
			}
			parent := &stack[len(stack)-1]
			if parent.name == "r" && name != "rPr" {
				parent.children++
			}
			switch {
			case parent.name == "r" && name == "t" && isWMLPrefixed(t):
				st := wmlSourceText{open: l.start, start: int(d.EndOffset())}
				raw := d.Raw()
				empty := len(raw) >= 2 && raw[len(raw)-2] == '/'
				if err := skipElement(d); err != nil {
					return wmlLayout{}, false
				}
				if empty {
					continue // <w:t/> holds no character and stays as it is
				}
				st.end, st.close = int(d.Offset()), int(d.EndOffset())
				if st.chars, st.at, ok = placeChars(span, st.start, st.end); !ok {
					return wmlLayout{}, false
				}
				texts = append(texts, st)
			case wmlTextContainers[name] && name != "p" && isWMLPrefixed(t):
				if name == "hyperlink" || name == "smartTag" || name == "sdt" {
					l.wrapper = len(wrappers)
					wrappers = append(wrappers, wmlWrapper{start: l.start})
				}
				if name == "fldSimple" { // a code, or an element around text
					nodes = append(nodes, wmlNode{key: wmlNodeKey(t), start: l.start, runStart: -1, runEnd: -1})
				}
				stack = append(stack, l)
			default:
				if err := skipElement(d); err != nil {
					return wmlLayout{}, false
				}
				switch name {
				case "rPr":
					parent.propsStart, parent.propsEnd = l.start, int(d.EndOffset())
				case "lastRenderedPageBreak":
				default:
					nodes = append(nodes, wmlNode{key: wmlNodeKey(t), start: l.start, end: int(d.EndOffset()), runStart: -1, runEnd: -1})
				}
			}
		case xml.EndElement:
			if len(stack) == 0 {
				return wmlLayout{}, false
			}
			l := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if l.name == "r" {
				for i := l.nodes; i < len(nodes); i++ {
					nodes[i].runStart, nodes[i].runEnd = l.start, int(d.EndOffset())
				}
				for i := l.texts; i < len(texts); i++ {
					texts[i].runStart, texts[i].runEnd, texts[i].alone = l.start, int(d.EndOffset()), l.children == 1
					texts[i].propsStart, texts[i].propsEnd = l.propsStart, l.propsEnd
				}
			}
			if l.wrapper >= 0 {
				wrappers[l.wrapper].end = int(d.EndOffset())
			}
			if l.name == "fldSimple" {
				nodes[l.nodes].end = int(d.EndOffset())
			}
		}
	}
}

// placeChars reads the character data span[start:end] and returns its
// characters and the offset each one starts at, with the end last. A line end
// is one character however the file writes it (XML 1.0 §2.11). The characters
// around a CDATA section or a comment have no offsets, so an edit writes such an
// element whole. It reports false for a child element or an unknown entity.
func placeChars(span []byte, start, end int) ([]rune, []int, bool) {
	var chars []rune
	var at []int
	for i := start; i < end; {
		at = append(at, i)
		switch span[i] {
		case '<':
			chars, ok := plainCharData(span[start:end])
			return chars, nil, ok
		case '\r':
			chars = append(chars, '\n')
			i++
			if i < end && span[i] == '\n' {
				i++
			}
		case '&':
			n := slices.Index(span[i:end], ';')
			if n < 0 {
				return nil, nil, false
			}
			c, ok := entityChar(string(span[i+1 : i+n]))
			if !ok {
				return nil, nil, false
			}
			chars = append(chars, c)
			i += n + 1
		default:
			c, n := utf8.DecodeRune(span[i:end])
			if c == utf8.RuneError && n < 2 {
				return nil, nil, false
			}
			chars = append(chars, c)
			i += n
		}
	}
	return chars, append(at, end), true
}

// plainCharData returns the text of an element that holds no other element.
func plainCharData(content []byte) ([]rune, bool) {
	d := newRawDecoder(content)
	var text strings.Builder
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return []rune(text.String()), true
		}
		if err != nil {
			return nil, false
		}
		switch t := tok.(type) {
		case xml.CharData:
			text.Write(t)
		case xml.Comment, xml.ProcInst:
		default:
			return nil, false
		}
	}
}

// entityChar returns the character an XML reference names: a predefined entity
// or a character reference, given without its & and ;.
func entityChar(name string) (rune, bool) {
	switch name {
	case "amp":
		return '&', true
	case "lt":
		return '<', true
	case "gt":
		return '>', true
	case "quot":
		return '"', true
	case "apos":
		return '\'', true
	}
	digits, base := strings.TrimPrefix(name, "#"), 10
	if digits == name {
		return 0, false
	}
	if hex, ok := strings.CutPrefix(digits, "x"); ok {
		digits, base = hex, 16
	}
	n, err := strconv.ParseUint(digits, base, 32)
	if err != nil || n > unicode.MaxRune || !utf8.ValidRune(rune(n)) {
		return 0, false
	}
	return rune(n), true
}

// paragraphSplices writes the edit m into the bytes its paragraph was read from.
// Each <w:t> keeps the bytes of the characters the edit kept and takes the new
// text placed in it, and text that no run can take gets one of its own
// (newRuns). A run the edit leaves with no content is taken out, and so
// is a link or another wrapper the edit removed with its text, unless it holds
// something else. It returns an error when the edit does more than that, or when
// the bytes do not hold the text as read.
func paragraphSplices(span []byte, m editMatch) ([]splice, error) {
	l, ok := layOutWMLParagraph(span)
	if !ok {
		return nil, errEditNotPlaced
	}
	gone, ok := m.removedWrappers(len(l.wrappers))
	if !ok {
		return nil, errEditMovesCodes
	}
	texts, ok := textsOfBlock(l.texts, m.read.chars)
	if !ok {
		return nil, errEditNotPlaced
	}
	if !m.keepsMovedWords(func(c int) string {
		t := textAt(texts, c)
		return string(span[t.propsStart:t.propsEnd])
	}) {
		return nil, errEditMovesCodes
	}
	out, err := m.newRuns(span, l, texts)
	if err != nil {
		return nil, err
	}
	m = m.withoutNewRuns()
	for _, i := range gone {
		if w := l.wrappers[i]; l.holdsOnly(w, texts) {
			out = append(out, splice{w.start, w.end, ""})
		}
	}
	first, e := 0, 0
	for _, t := range texts {
		end := first + len(t.chars)
		content, text, n := t.edited(span, m, e, func(c int) bool { return c < end })
		changed := string(span[t.start:t.end]) != content
		if t.at == nil {
			changed = text != string(t.chars)
		}
		e += n
		first = end
		switch {
		case !changed:
		case text != "":
			tag := string(span[t.open:t.start])
			out = append(out, splice{t.open, t.start, spacePreservingTag(tag, text)}, splice{t.start, t.end, content})
		case t.alone:
			out = append(out, splice{t.runStart, t.runEnd, ""})
		default:
			out = append(out, splice{t.open, t.close, ""})
		}
	}
	return out, nil
}

// edited returns the content of the element after the edit m, as bytes and as
// text, and the number of edited characters in it. They start at the edited
// character e, and run on while the character as read that they are written in
// is one of the element's.
func (t wmlSourceText) edited(span []byte, m editMatch, e int, own func(read int) bool) (content, text string, n int) {
	var out, plain strings.Builder
	for ; e < len(m.from) && own(m.from[e]); e++ {
		plain.WriteRune(m.edited.chars[e])
		n++
		if !m.kept[e] || t.at == nil {
			out.WriteString(xmlesc.Text(string(m.edited.chars[e])))
			continue
		}
		c := m.from[e] - t.first
		out.Write(span[t.at[c]:t.at[c+1]])
	}
	return out.String(), plain.String(), n
}

// maxTextPlaces bounds the work of textsOfBlock on a paragraph of many equal
// texts. The reader leaves few texts out, so an ordinary paragraph needs one or
// two places for each.
const maxTextPlaces = 1 << 20

// textAt returns the element of texts, those of a block, that holds the character
// number c of the block's text.
func textAt(texts []wmlSourceText, c int) wmlSourceText {
	i, _ := slices.BinarySearchFunc(texts, c, func(t wmlSourceText, c int) int {
		switch {
		case c < t.first:
			return 1
		case c >= t.first+len(t.chars):
			return -1
		}
		return 0
	})
	return texts[i]
}

// textsOfBlock returns the <w:t> elements whose text the block holds. The
// reader leaves some out, the result of a page number field for one, so chars,
// the block's text, is made of a selection of them in order. It reports false
// unless exactly one selection gives chars.
func textsOfBlock(texts []wmlSourceText, chars []rune) ([]wmlSourceText, bool) {
	// left[i] is the number of characters in texts[i:].
	left := make([]int, len(texts)+1)
	for i, t := range slices.Backward(texts) {
		left[i] = left[i+1] + len(t.chars)
	}
	// ways[i] counts, for each place in chars, the selections of texts[i:]
	// that give the rest of chars, up to two.
	ways := make([]map[int]int, len(texts)+1)
	places := 0
	var count func(i, at int) int
	count = func(i, at int) int {
		if left[i] < len(chars)-at || places > maxTextPlaces {
			return 0
		}
		if i == len(texts) {
			return 1
		}
		if n, ok := ways[i][at]; ok {
			return n
		}
		t := texts[i].chars
		n := count(i+1, at)
		if n < 2 && len(t) > 0 && at+len(t) <= len(chars) && slices.Equal(t, chars[at:at+len(t)]) {
			n += count(i+1, at+len(t))
		}
		if ways[i] == nil {
			ways[i] = map[int]int{}
		}
		places++
		ways[i][at] = min(n, 2)
		return ways[i][at]
	}
	if count(0, 0) != 1 || places > maxTextPlaces {
		return nil, false
	}
	var out []wmlSourceText
	at := 0
	for i, t := range texts {
		if count(i+1, at) == 1 {
			continue
		}
		t.first = at
		out = append(out, t)
		at += len(t.chars)
	}
	return out, true
}

// removedWrappers returns the indexes of the paragraph's wrappers the edit
// removed, of n in all. It reports false when the edit did more to the codes
// than empty some pairs and drop them.
func (m *editMatch) removedWrappers(n int) ([]int, bool) {
	if m.addsCodes {
		return nil, false
	}
	var gone []int
	wrapper := 0
	for i, t := range m.read.tokens {
		if m.dropped[i] && t.code.kind == 'p' {
			return nil, false
		}
		if t.code.kind == 'o' && isWMLWrapperType(t.code.typ) {
			if m.dropped[i] {
				gone = append(gone, wrapper)
			}
			wrapper++
		}
	}
	if len(gone) > 0 && wrapper != n {
		return nil, false
	}
	return gone, true
}

// isWMLWrapperType reports whether a paired code of this type stands for an
// element around runs, rather than for a property of the runs inside it.
func isWMLWrapperType(t string) bool {
	return t == TypeHyperlink || t == TypeSmartTag || t == TypeRevisionIns || t == TypeSDT
}

// spacePreservingTag returns the <w:t> start tag for text, with
// xml:space="preserve" when text starts or ends with white space.
func spacePreservingTag(openTag, text string) string {
	if strings.Trim(text, xmlWhitespace) == text {
		return openTag
	}
	if start, end, ok := attrValueSpan([]byte(openTag), "xml:space"); ok {
		return openTag[:start] + "preserve" + openTag[end:]
	}
	name := openTag[:strings.IndexAny(openTag, " \t\r\n/>")]
	return name + ` xml:space="preserve"` + openTag[len(name):]
}
