// How the text of a Word document looks: the colours, the alignment and the size
// that apply after the document defaults, the styles, the table styles and the
// theme (ECMA-376-1 §17.7.2). It is recorded beside the text (model.AnnoAppearance
// and model.OverlayAppearance) and never written back: the skeleton holds the
// markup itself.

package openxml

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/model"
)

// shade is what one level of a document says of a colour.
type shade struct {
	said  saying
	color model.Color
}

type saying int

const (
	// unsaid leaves the colour to the level below.
	unsaid saying = iota
	// saidNone takes the colour of the level below away.
	saidNone
	// saidColor names one.
	saidColor
	// saidUnknown names one this reader cannot tell, such as a pattern.
	saidUnknown
)

func (s shade) over(below shade) shade {
	if s.said == unsaid {
		return below
	}
	return s
}

// textLook is what run properties say. size is in half-points, 0 where they do
// not say.
type textLook struct {
	ink, highlight, back shade
	size                 int
}

func (l textLook) over(below textLook) textLook {
	l.ink, l.highlight, l.back = l.ink.over(below.ink), l.highlight.over(below.highlight), l.back.over(below.back)
	if l.size == 0 {
		l.size = below.size
	}
	return l
}

// wmlLook is what a style, or one part of a table style, says.
type wmlLook struct {
	align      model.Align // AlignStart where it says so, "" where it does not
	back, cell shade
	text       textLook
}

func (l wmlLook) over(below wmlLook) wmlLook {
	if l.align == "" {
		l.align = below.align
	}
	l.back, l.cell, l.text = l.back.over(below.back), l.cell.over(below.cell), l.text.over(below.text)
	return l
}

// wmlShading is a <w:shd> (ECMA-376-1 §17.3.5) as the document states it.
type wmlShading struct {
	pattern     string
	color, fill wmlColor
}

// runLook is what the properties of one run state directly, before the styles
// and the theme are looked up.
type runLook struct {
	style, highlight, size string
	color                  wmlColor
	shading                wmlShading
}

// attrs gives an element's attributes by their local names, "" for an absent one.
type attrs func(name string) string

func attrsOf(t xml.StartElement) attrs {
	return func(name string) string { return attrLocalVal(t, name) }
}

// rawAttrs finds the first <w:name> of a captured property element and gives its
// attributes, and nil where there is none. A tracked change holds the properties
// from before it, so the search ends there.
func rawAttrs(raw, name string) attrs {
	if i := strings.Index(raw, "PrChange"); i >= 0 {
		raw = raw[:i]
	}
	for {
		_, after, found := strings.Cut(raw, "<w:"+name)
		if !found {
			return nil
		}
		raw = after
		if after != "" && strings.ContainsRune(" \t\r\n/>", rune(after[0])) {
			break
		}
	}
	tag, _, _ := strings.Cut(raw, ">")
	return func(name string) string {
		_, after, found := strings.Cut(tag, "w:"+name+`="`)
		if !found {
			return ""
		}
		value, _, _ := strings.Cut(after, `"`)
		return value
	}
}

// read takes one child of a <w:rPr>.
func (l *runLook) read(name string, a attrs) {
	switch name {
	case "rStyle":
		l.style = a("val")
	case "highlight":
		l.highlight = a("val")
	case "sz":
		l.size = a("val")
	case "color":
		l.color = wmlColor{a("val"), a("themeColor"), a("themeTint"), a("themeShade")}
	case "shd":
		l.shading = shadingOf(a)
	}
}

func shadingOf(a attrs) wmlShading {
	return wmlShading{
		pattern: a("val"),
		color:   wmlColor{a("color"), a("themeColor"), a("themeTint"), a("themeShade")},
		fill:    wmlColor{a("fill"), a("themeFill"), a("themeFillTint"), a("themeFillShade")},
	}
}

// wmlHighlights are the colours of ST_HighlightColor (ECMA-376-1 §17.18.40).
var wmlHighlights = map[string]model.Color{
	"black": model.RGB(0, 0, 0), "white": model.RGB(255, 255, 255),
	"red": model.RGB(255, 0, 0), "green": model.RGB(0, 255, 0), "blue": model.RGB(0, 0, 255),
	"cyan": model.RGB(0, 255, 255), "magenta": model.RGB(255, 0, 255), "yellow": model.RGB(255, 255, 0),
	"darkRed": model.RGB(128, 0, 0), "darkGreen": model.RGB(0, 128, 0), "darkBlue": model.RGB(0, 0, 128),
	"darkCyan": model.RGB(0, 128, 128), "darkMagenta": model.RGB(128, 0, 128), "darkYellow": model.RGB(128, 128, 0),
	"darkGray": model.RGB(128, 128, 128), "lightGray": model.RGB(192, 192, 192),
}

// ink is what a <w:color> says. "auto" is the default colour: black, or white on
// a dark background.
func (th theme) ink(c wmlColor) shade {
	if c == (wmlColor{}) {
		return shade{}
	}
	if color, ok := th.resolve(c); ok {
		return shade{saidColor, color}
	}
	return shade{said: saidNone}
}

// shading is what a <w:shd> says. A pattern is drawn in its colour over its fill,
// so a percentage is a mix of the two.
func (th theme) shading(s wmlShading) shade {
	switch {
	case s == wmlShading{}:
		return shade{}
	case s.pattern == "nil":
		return shade{said: saidNone}
	}
	fill, filled := th.resolve(s.fill)
	auto := s.fill.theme == "" && (s.fill.value == "auto" || s.fill.value == "")
	part, percent := strings.CutPrefix(s.pattern, "pct")
	n, err := strconv.Atoi(part)
	switch {
	case s.pattern == "clear" || s.pattern == "":
		switch {
		case filled:
			return shade{saidColor, fill}
		case auto:
			return shade{said: saidNone}
		}
	case s.pattern == "solid" || percent && err == nil && n > 0 && n <= 100:
		if s.pattern == "solid" {
			n = 100
		}
		over, ok := th.resolve(s.color)
		if !ok && s.color.theme == "" && (s.color.value == "auto" || s.color.value == "") {
			over, ok = model.RGB(0, 0, 0), true
		}
		if auto {
			fill, filled = model.RGB(255, 255, 255), true
		}
		switch {
		case ok && n == 100:
			return shade{saidColor, over}
		case ok && filled:
			return shade{saidColor, blend(over, fill, float64(n)/100)}
		}
	}
	return shade{said: saidUnknown}
}

func (th theme) text(l runLook) textLook {
	out := textLook{ink: th.ink(l.color), back: th.shading(l.shading)}
	if l.highlight != "" {
		out.highlight = shade{said: saidNone}
		if c, ok := wmlHighlights[l.highlight]; ok {
			out.highlight = shade{saidColor, c}
		}
	}
	if n, err := strconv.Atoi(l.size); err == nil && n > 0 {
		out.size = n
	}
	return out
}

// wmlAlign reads ST_Jc (ECMA-376-1 §17.18.44). Word lays "left" out at the start
// of a paragraph whose text runs from right to left too.
func wmlAlign(v string) model.Align {
	switch v {
	case "left", "start":
		return model.AlignStart
	case "right", "end":
		return model.AlignEnd
	case "center":
		return model.AlignCenter
	case "both", "distribute", "thaiDistribute", "lowKashida", "mediumKashida", "highKashida":
		return model.AlignJustify
	}
	return ""
}

// wmlStyle is a <w:style> (ECMA-376-1 §17.7.4.17) as the file states it.
type wmlStyle struct {
	kind, name, basedOn string
	look                wmlLook
	// parts is what a table style says of the parts of the table, and bandRows
	// and bandColumns how many rows and columns one of its bands has, 0 where it
	// does not say.
	parts                 []stylePart
	bandRows, bandColumns int
}

// stylePart is what a table style says of one part of the table.
type stylePart struct {
	part tablePart
	look wmlLook
}

// tablePart is a part of a table with a look of its own.
type tablePart int

const (
	partWhole tablePart = iota
	partFirstRow
	partLastRow
	partFirstColumn
	partLastColumn
	partOddColumns
	partEvenColumns
	partOddRows
	partEvenRows
	partTopRight
	partTopLeft
	partBottomRight
	partBottomLeft
	tableParts
)

// tablePartNames are the values of ST_TblStyleOverrideType (ECMA-376-1
// §17.18.89).
var tablePartNames = map[string]tablePart{
	"wholeTable": partWhole, "firstRow": partFirstRow, "lastRow": partLastRow,
	"firstCol": partFirstColumn, "lastCol": partLastColumn,
	"band1Vert": partOddColumns, "band2Vert": partEvenColumns, "band1Horz": partOddRows, "band2Horz": partEvenRows,
	"neCell": partTopRight, "nwCell": partTopLeft, "seCell": partBottomRight, "swCell": partBottomLeft,
}

// tableLook is a table style with what it takes from the styles it is based on.
type tableLook struct {
	parts                 [tableParts]wmlLook
	bandRows, bandColumns int
}

// wmlLooks is the styles and the theme of a Word document.
type wmlLooks struct {
	theme    theme
	defaults wmlLook
	styles   map[string]*wmlStyle
	// paragraph and table are the ids of the default styles.
	paragraph, table string
	// What styles and runs come to, by the style's id and by what the run says.
	texts  memo[string, wmlLook]
	tables memo[string, *tableLook]
	runs   memo[runLook, textLook]
}

// memo keeps what has been worked out, up to a number of entries that is far more
// than a real document has.
type memo[K comparable, V any] map[K]V

const mostRemembered = 1000

func (m *memo[K, V]) get(k K, work func() V) V {
	if v, ok := (*m)[k]; ok {
		return v
	}
	v := work()
	if *m == nil || len(*m) >= mostRemembered {
		*m = memo[K, V]{}
	}
	(*m)[k] = v
	return v
}

// readWMLLooks reads word/styles.xml. A document with neither styles nor a theme
// still states colours on its runs.
func readWMLLooks(stylesXML []byte, th theme) *wmlLooks {
	w := &wmlLooks{theme: th, styles: map[string]*wmlStyle{}}
	dec := xml.NewDecoder(bytes.NewReader(stylesXML))
	var path []string
	var style *wmlStyle
	part, known := partWhole, false
	var run runLook
	// look is what the properties being read belong to.
	look := &w.defaults
	for {
		tok, err := dec.Token()
		if err != nil {
			return w // the end, or a malformed rest
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name, parent := t.Name.Local, ""
			if strings.HasSuffix(name, "PrChange") {
				if dec.Skip() != nil {
					return w
				}
				continue
			}
			if len(path) > 0 {
				parent = path[len(path)-1]
			}
			path = append(path, name)
			a := attrsOf(t)
			switch {
			case name == "style":
				style = &wmlStyle{kind: a("type")}
				if style.kind == "" {
					style.kind = "paragraph"
				}
				id := a("styleId")
				w.styles[id] = style
				if v := a("default"); v != "" && onOffValue(v) {
					switch style.kind {
					case "paragraph":
						w.paragraph = id
					case "table":
						w.table = id
					}
				}
				look = &style.look
			case style != nil && parent == "style" && name == "name":
				style.name = strings.ToLower(a("val"))
			case style != nil && parent == "style" && name == "basedOn":
				style.basedOn = a("val")
			case style != nil && name == "tblStylePr":
				part, known = tablePartNames[a("type")]
				look = &wmlLook{}
			case name == "tblStyleRowBandSize" && style != nil:
				style.bandRows = bandSize(a("val"))
			case name == "tblStyleColBandSize" && style != nil:
				style.bandColumns = bandSize(a("val"))
			case name == "rPr":
				run = runLook{}
			case parent == "rPr":
				run.read(name, a)
			case parent == "pPr" && name == "jc":
				look.align = wmlAlign(a("val"))
			case parent == "pPr" && name == "shd":
				look.back = th.shading(shadingOf(a))
			case (parent == "tcPr" || parent == "tblPr") && name == "shd":
				look.cell = th.shading(shadingOf(a))
			}
		case xml.EndElement:
			if len(path) > 0 {
				path = path[:len(path)-1]
			}
			switch t.Name.Local {
			case "rPr":
				// The properties of a paragraph mark are no text's.
				if len(path) == 0 || path[len(path)-1] != "pPr" {
					look.text = th.text(run)
				}
			case "tblStylePr":
				if style == nil {
					continue
				}
				if known && !slices.ContainsFunc(style.parts, func(p stylePart) bool { return p.part == part }) {
					style.parts = append(style.parts, stylePart{part, *look})
				}
				look = &style.look
			case "style":
				style, look = nil, &wmlLook{}
			case "docDefaults":
				look = &wmlLook{}
			}
		}
	}
}

func bandSize(v string) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// maxStyleLinks is how many styles one style can take something from. A file can
// name a longer chain, or a circle.
const maxStyleLinks = 64

// chain is the style of a kind and the ones it is based on, nearest first. It is
// empty where the document has no such style.
func (w *wmlLooks) chain(id, kind string) []*wmlStyle {
	var out []*wmlStyle
	for len(out) < maxStyleLinks {
		s := w.styles[id]
		if s == nil || s.kind != kind || slices.Contains(out, s) {
			break
		}
		out = append(out, s)
		id = s.basedOn
	}
	return out
}

// styleLook is what a paragraph or a character style says, with what it takes
// from the ones it is based on.
func (w *wmlLooks) styleLook(id, kind string) wmlLook {
	return w.texts.get(id, func() wmlLook {
		var look wmlLook
		for _, s := range w.chain(id, kind) {
			look = look.over(s.look)
		}
		return look
	})
}

// tableStyle is the same for a table style, and nil where the document has none.
func (w *wmlLooks) tableStyle(id string) *tableLook {
	return w.tables.get(id, func() *tableLook {
		chain := w.chain(id, "table")
		if len(chain) == 0 {
			return nil
		}
		out := &tableLook{}
		for _, s := range chain {
			for _, p := range s.parts {
				out.parts[p.part] = out.parts[p.part].over(p.look)
			}
			out.parts[partWhole] = out.parts[partWhole].over(s.look)
			out.bandRows, out.bandColumns = cmp.Or(out.bandRows, s.bandRows), cmp.Or(out.bandColumns, s.bandColumns)
		}
		out.bandRows, out.bandColumns = max(out.bandRows, 1), max(out.bandColumns, 1)
		return out
	})
}

// paragraphStyle is what the style of a paragraph says, or the default style
// where it names none.
func (w *wmlLooks) paragraphStyle(id string) wmlLook {
	if s := w.styles[id]; s == nil || s.kind != "paragraph" {
		id = w.paragraph
	}
	return w.styleLook(id, "paragraph")
}

// text is what a run states itself, over what its character style says. The
// colour of a link is the view's own, so the style Word gives the text of a link
// says none.
func (w *wmlLooks) text(run *runLook) textLook {
	if run == nil {
		return textLook{}
	}
	return w.runs.get(*run, func() textLook {
		out := w.theme.text(*run)
		s := w.styles[run.style]
		if s == nil || s.kind != "character" {
			return out
		}
		below := w.styleLook(run.style, "character").text
		if s.name == "hyperlink" || s.name == "followedhyperlink" {
			below.ink = shade{}
		}
		return out.over(below)
	})
}

// bodySize is the size every other one is measured against, in half-points: the
// one of the default paragraph style over the document defaults. A document that
// states neither has the 10 points of ECMA-376-1 §17.3.2.38.
func (w *wmlLooks) bodySize() int {
	if n := w.paragraphStyle("").over(w.defaults).text.size; n > 0 {
		return n
	}
	return 20
}

// plain reports whether text in the colour c looks like the default text of the
// document.
func (w *wmlLooks) plain(c model.Color) bool {
	if d := w.paragraphStyle("").over(w.defaults).text.ink; d.said == saidColor {
		return c.Value == d.color.Value
	}
	return c == model.Color{} || c.Value == "#000000"
}

// lookStretch is how the text of a textRun looks up to its rune end, from the
// end of the stretch before.
type lookStretch struct {
	end  int
	look *runLook
}

// runLooks is how each stretch of tr's text looks.
func runLooks(tr textRun) []lookStretch {
	if tr.looks != nil {
		return tr.looks
	}
	return []lookStretch{{end: utf8.RuneCountInString(tr.text), look: tr.props.look}}
}

// appendRunLooks adds the stretches of tr's text to looks, in place. A stretch
// that looks like the one before it makes that one longer.
func appendRunLooks(looks []lookStretch, tr textRun) []lookStretch {
	shift := looks[len(looks)-1].end
	for _, st := range runLooks(tr) {
		st.end += shift
		if last := &looks[len(looks)-1]; last.look.same(st.look) {
			last.end = st.end
			continue
		}
		looks = append(looks, st)
	}
	return looks
}

// same reports whether two runs state the same.
func (l *runLook) same(o *runLook) bool {
	if l == nil || o == nil {
		return l == o
	}
	return *l == *o
}

// textStretch is a stretch of a block's text, up to its rune end.
type textStretch struct {
	lookStretch
	link bool
}

// wmlTableStyle is what an open table says of the look of its cells.
type wmlTableStyle struct {
	style *tableLook
	fill  shade
	// under is what shows through a cell with no shading: the cell around the
	// table.
	under shade
	// gridColumns is how many columns the table's <w:tblGrid> has.
	gridColumns int
	// tableOptions says lastRow only where the open row does.
	tableOptions
	// cellProps is the open cell's captured <w:tcPr>, cell what it comes to once
	// cellRead, and cellText whether a block carries it.
	cellProps          string
	cell               wmlLook
	cellRead, cellText bool
}

// openTableLook begins a table on the background under.
func (p *wmlParser) openTableLook(under shade) {
	p.look = wmlTableStyle{under: under}
	if p.looks != nil {
		p.look.style = p.looks.tableStyle(p.looks.table)
	}
}

// readTableLook reads the open table's captured <w:tblPr>. A table with no
// <w:tblLook> uses its style's bands and none of its other parts
// (ECMA-376-1 §17.4.55).
func (p *wmlParser) readTableLook(raw string) {
	if p.looks == nil || p.group == nil {
		return
	}
	t := &p.look
	if a := rawAttrs(raw, "tblStyle"); a != nil {
		if s := p.looks.tableStyle(a("val")); s != nil {
			t.style = s
		}
	}
	if a := rawAttrs(raw, "shd"); a != nil {
		t.fill = p.looks.theme.shading(shadingOf(a))
	}
	flag := func(string, uint64) bool { return false }
	if a := rawAttrs(raw, "tblLook"); a != nil {
		bits, _ := strconv.ParseUint(a("val"), 16, 32)
		flag = func(name string, bit uint64) bool {
			if v := a(name); v != "" {
				return onOffValue(v)
			}
			return bits&bit != 0
		}
	}
	t.firstRow, t.firstColumn, t.lastColumn = flag("firstRow", 0x20), flag("firstColumn", 0x80), flag("lastColumn", 0x100)
	t.noRowBands, t.noColumnBands = flag("noHBand", 0x200), flag("noVBand", 0x400)
}

// inLastRow reports whether the captured properties of a row or a cell say that
// it is in the last row of a table whose style treats that row differently. The
// reader comes to a row without knowing whether another follows.
func inLastRow(raw string) bool {
	a := rawAttrs(raw, "cnfStyle")
	if a == nil {
		return false
	}
	if v := a("lastRow"); v != "" {
		return onOffValue(v)
	}
	v := a("val")
	return len(v) > 1 && v[1] == '1'
}

// cellLook is what the open cell says, over the parts of the table style it is in
// (ECMA-376-1 §17.7.6).
func (p *wmlParser) cellLook() wmlLook {
	t := &p.look
	if t.cellRead {
		return t.cell
	}
	t.cellRead = true
	t.cell = wmlLook{cell: t.fill}
	if a := rawAttrs(t.cellProps, "shd"); a != nil {
		t.cell.cell = p.looks.theme.shading(shadingOf(a)).over(t.fill)
	}
	if t.style == nil {
		return t.cell
	}
	spot := t.tableOptions
	spot.lastRow = t.lastRow || inLastRow(t.cellProps)
	spot.bandRows, spot.bandColumns = t.style.bandRows, t.style.bandColumns
	lastColumn := t.gridColumns > 0 && p.cellCol+p.cellSpan >= t.gridColumns
	look := wmlLook{}
	for _, part := range spot.partsAt(p.row-1, p.cellCol, spot.lastRow, lastColumn) {
		look = t.style.parts[part].over(look)
	}
	t.cell = t.cell.over(look)
	return t.cell
}

// tableOptions are the parts of its style a table uses, and how many rows and
// columns one of the bands has.
type tableOptions struct {
	firstRow, lastRow, firstColumn, lastColumn bool
	noRowBands, noColumnBands                  bool
	bandRows, bandColumns                      int
}

// partsAt lists the parts of a table style that a cell is in, each over the ones
// before it (ECMA-376-1 §17.7.6). row and column count from 0.
func (o tableOptions) partsAt(row, column int, lastRow, lastColumn bool) []tablePart {
	firstRow, firstColumn := o.firstRow && row == 0, o.firstColumn && column == 0
	lastRow, lastColumn = o.lastRow && lastRow, o.lastColumn && lastColumn
	out := append(make([]tablePart, 0, tableParts), partWhole)
	part := func(in bool, part tablePart) {
		if in {
			out = append(out, part)
		}
	}
	if !o.noColumnBands && !firstColumn && !lastColumn {
		if o.firstColumn {
			column--
		}
		odd := column/max(o.bandColumns, 1)%2 == 0
		part(odd, partOddColumns)
		part(!odd, partEvenColumns)
	}
	if !o.noRowBands && !firstRow && !lastRow {
		if o.firstRow {
			row--
		}
		odd := row/max(o.bandRows, 1)%2 == 0
		part(odd, partOddRows)
		part(!odd, partEvenRows)
	}
	part(firstRow, partFirstRow)
	part(lastRow, partLastRow)
	part(firstColumn, partFirstColumn)
	part(lastColumn, partLastColumn)
	part(firstRow && firstColumn, partTopLeft)
	part(firstRow && lastColumn, partTopRight)
	part(lastRow && firstColumn, partBottomLeft)
	part(lastRow && lastColumn, partBottomRight)
	return out
}

// closeCellLook ends the open cell. One without text has no block to carry its
// colour, so it goes with the size of the table. A cell that continues a merge
// is part of the cell above, unless that one has no text either.
func (p *wmlParser) closeCellLook() {
	if p.looks == nil || p.sizes == nil || p.look.cellText || p.vMerged && p.vmergeOpen[p.cellCol] != nil {
		return
	}
	if fill := p.cellLook().cell; fill.said == saidColor {
		p.sizes.Blank(p.row, p.cellCol+1, p.cellSpan, fill.color)
	}
}

// markAppearance records how a paragraph looks. raw is its captured <w:pPr>, and
// the stretches of its text are the ones buildBlock left.
func (p *wmlParser) markAppearance(b *model.Block, styleID, raw string) {
	w, stretches := p.looks, p.stretches
	p.stretches = nil
	if w == nil {
		return
	}
	raw, _, _ = strings.Cut(raw, "<w:rPr") // the paragraph mark's own
	para := wmlLook{}
	if a := rawAttrs(raw, "jc"); a != nil {
		para.align = wmlAlign(a("val"))
	}
	if a := rawAttrs(raw, "shd"); a != nil {
		para.back = w.theme.shading(shadingOf(a))
	}
	style := w.paragraphStyle(styleID)
	para = para.over(style)
	cell, under := wmlLook{}, shade{}
	if p.cellDepth > 0 && p.group != nil {
		cell, under = p.cellLook(), p.look.under
	}
	para = para.over(cell).over(w.defaults)

	// A heading is large because it is one, and its role says so.
	body := w.bodySize()
	if r := roleForParaStyle(styleID, p.roleStyles).role; r == model.RoleHeading || r == model.RoleTitle {
		if n := para.text.size; n > 0 {
			body = n
		}
	}

	whole := model.AppearanceAnnotation{Align: para.align, Background: para.back.color, CellBackground: cell.cell.color}
	if whole.Align == model.AlignStart {
		whole.Align = ""
	}
	looks := make([]model.Look, 0, len(stretches))
	for _, st := range stretches {
		text := w.text(st.look).over(para.text)
		back := text.back
		if text.highlight.said == saidColor {
			back = text.highlight
		}
		look := model.Look{End: st.end, Color: text.ink.color, Background: back.color}
		// A colour that was chosen for a background nobody can tell is left out
		// with it.
		behind := shade{}
		for _, s := range []shade{back, para.back, cell.cell, under} {
			if s.said == saidColor || s.said == saidUnknown {
				behind = s
				break
			}
		}
		link := look.Color.Theme == model.ThemeHyperlink || look.Color.Theme == model.ThemeFollowedHyperlink
		if behind.said == saidUnknown || st.link && link || w.plain(look.Color) {
			look.Color = model.Color{}
		}
		if text.size > 0 {
			look.Size = model.SizeAgainst(float64(text.size) / float64(body))
		}
		looks = append(looks, look)
	}
	b.MarkAppearance(whole, looks)
}
