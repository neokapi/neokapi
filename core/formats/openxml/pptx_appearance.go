// How the text of a presentation looks. A slide states little of it: a
// placeholder takes its properties from its layout, that one from its master,
// and every text ends at the text styles of the master or of the presentation
// (ECMA-376-1 §19.3.1.36 and §21.1.2.4). As for a Word document it is recorded
// beside the text and never written back.

package openxml

import (
	"bytes"
	"encoding/xml"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

const (
	relTypeNotesMaster = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesMaster"
	relTypeTableStyles = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/tableStyles"
)

// deckLooks is what the parts beside the slides say. Each is read once, when a
// slide first asks for it, however many others name it.
type deckLooks struct {
	info *containerInfo
	// open reads a part of the package, nil for one that is not there.
	open func(part string) []byte
	// templates are the layouts and masters read so far, and themes the themes, by
	// their part.
	templates map[string]*templateLooks
	themes    map[string]dmlTheme
	// text is the presentation's own text style, for a text in no placeholder.
	text *dmlListStyle
	// tables are the table styles the file describes, by their id.
	tables map[string]*dmlTableStyle
}

// templateLooks is what a layout or a master says.
type templateLooks struct {
	palette
	shapes *placeholderSet[*shapeLooks]
	// title, body and other are the text styles of a master.
	title, body, other *dmlListStyle
}

// shapeLooks is what a shape says: its fill, the colour its style gives a text,
// and its own list style.
type shapeLooks struct {
	fill, ink dmlFill
	list      *dmlListStyle
}

func readDeckLooks(info *containerInfo, open func(part string) []byte) *deckLooks {
	d := &deckLooks{info: info, open: open, templates: map[string]*templateLooks{}, themes: map[string]dmlTheme{}}
	main := info.mainDocumentPart
	d.text = readDMLListStyle(dmlNodeNamed(open(main), "defaultTextStyle"))
	if part := info.related(main, relTypeTableStyles); part != "" {
		d.tables = readTableStyles(open(part))
	}
	return d
}

// template reads a layout or a master once.
func (d *deckLooks) template(part string) *templateLooks {
	if t, ok := d.templates[part]; ok || part == "" {
		return t
	}
	data := d.open(part)
	t := &templateLooks{shapes: readPlaceholderLooks(data)}
	t.dmlTheme = d.theme(d.info.related(part, relTypeTheme))
	t.names = readColorNames(dmlNodeNamed(data, "clrMap"))
	if styles := dmlNodeNamed(data, "txStyles"); styles != nil {
		t.title = readDMLListStyle(styles.child("titleStyle"))
		t.body = readDMLListStyle(styles.child("bodyStyle"))
		t.other = readDMLListStyle(styles.child("otherStyle"))
	} else if notes := readDMLListStyle(dmlNodeNamed(data, "notesStyle")); notes != nil {
		t.title, t.body, t.other = notes, notes, notes
	}
	d.templates[part] = t
	return t
}

func (d *deckLooks) theme(part string) dmlTheme {
	t, ok := d.themes[part]
	if !ok && part != "" {
		t = readDMLTheme(d.open(part))
		d.themes[part] = t
	}
	return t
}

// readPlaceholderLooks reads the placeholders of a layout or a master.
func readPlaceholderLooks(data []byte) *placeholderSet[*shapeLooks] {
	set := newPlaceholderSet[*shapeLooks]()
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return set // the end, or a malformed rest
		}
		t, ok := tok.(xml.StartElement)
		if !ok || t.Name.Local != "sp" {
			continue
		}
		sp, err := readDMLNode(dec, t.Copy(), 0)
		if err != nil {
			return set
		}
		if ph := sp.child("nvSpPr").child("nvPr").child("ph"); ph != nil {
			look := &shapeLooks{list: readDMLListStyle(sp.child("txBody").child("lstStyle"))}
			look.readProperties(sp.child("spPr"))
			look.readStyle(sp.child("style"))
			set.add(ph.attr("type"), ph.attr("idx"), look)
		}
	}
}

// readProperties takes a <p:spPr>.
func (s *shapeLooks) readProperties(n *dmlNode) { s.fill = readDMLFill(n) }

// readStyle takes a <p:style>, whose fill holds where the shape states none.
func (s *shapeLooks) readStyle(n *dmlNode) {
	s.fill = s.fill.over(readDMLFill(n))
	if font := n.child("fontRef"); font != nil && len(font.children) > 0 {
		s.ink = dmlSolid(font)
	}
}

// slideLooks is what holds for the part being parsed: a slide, its notes, or a
// layout or a master itself.
type slideLooks struct {
	palette
	deck *deckLooks
	data []byte
	// layout and master are the parts the slide takes from. Either can be nil.
	layout, master *templateLooks
	// page is the colour a slide has without a background of its own, and text the
	// one a text has that says none.
	page, text model.Color
	// peeked is the end of the last element read ahead, and counted the end of the
	// last table whose rows were.
	peeked, counted int64

	// shape is the open shape, and list the list style of the open text.
	shape shapeLooks
	list  *dmlListStyle
	runs  memo[string, dmlText]

	table dmlTable
	cell  *dmlCell
}

// slide gives what holds for a part, and nil for a part that is drawn in no
// theme, such as a comment.
func (d *deckLooks) slide(part string, data []byte) *slideLooks {
	if d == nil {
		return nil
	}
	s := &slideLooks{deck: d, data: data}
	switch {
	case strings.HasPrefix(part, "ppt/slideMasters/"), strings.HasPrefix(part, "ppt/notesMasters/"):
		s.master = d.template(part)
	case d.info.related(part, relTypeSlideMaster) != "":
		s.master = d.template(d.info.related(part, relTypeSlideMaster))
	case d.info.related(part, relTypeSlideLayout) != "":
		layout := d.info.related(part, relTypeSlideLayout)
		s.layout, s.master = d.template(layout), d.template(d.info.related(layout, relTypeSlideMaster))
	case d.info.related(part, relTypeNotesMaster) != "":
		s.layout = d.template(d.info.related(part, relTypeNotesMaster))
		s.master = s.layout
	}
	if s.master == nil {
		return nil
	}
	s.palette = s.master.palette
	if own := readColorNames(dmlNodeNamed(data, "overrideClrMapping")); own != nil {
		s.names = own
	}
	s.page = s.theme[s.themeColor("bg1")]
	s.text = s.theme[s.themeColor("tx1")]
	return s
}

// peek reads the element at off without moving the parser on. Each byte of the
// part is read ahead once: an element inside one that was read is left alone.
func (s *slideLooks) peek(off int64) *dmlNode {
	if off < s.peeked || off >= int64(len(s.data)) {
		return nil
	}
	n, length := parseDMLNode(s.data[off:])
	s.peeked = off + length
	return n
}

// open takes an element the parser passes, at off.
func (s *slideLooks) open(name string, off int64) {
	if s == nil {
		return
	}
	switch name {
	case "sp", "pic", "graphicFrame", "cxnSp":
		s.shape = shapeLooks{}
	case "spPr":
		s.shape.readProperties(s.peek(off))
	case "style":
		s.shape.readStyle(s.peek(off))
	case "tbl":
		s.table = dmlTable{}
	case "tblPr":
		s.openTable(s.peek(off), off)
	case "tcPr":
		if s.cell != nil {
			s.cell.fill = readDMLFill(s.peek(off))
		}
	}
}

// inherited is what a paragraph has at its level without its own properties, and
// the size a text of its kind has on the master. phType is "" for a shape that is
// no placeholder.
func (s *slideLooks) inherited(phType, phIdx string, level int) (dmlText, int) {
	text := s.list.at(level)
	var below *dmlListStyle
	switch {
	case phType == "":
		text.ink = text.ink.over(s.shape.ink)
		if s.cell != nil {
			text.ink = text.ink.over(s.cell.ink)
		}
		below = s.deck.text
		if below == nil {
			below = s.master.other
		}
	default:
		if on, ok := s.layoutShape(phType, phIdx); ok {
			text = text.over(on.list.at(level))
		}
		if on, ok := s.master.shapes.onMaster(phType); ok {
			text = text.over(on.list.at(level))
		}
		text.ink = text.ink.over(s.shape.ink)
		switch masterPlaceholderType(phType) {
		case "title":
			below = s.master.title
		case "body":
			below = s.master.body
		default:
			below = s.master.other
		}
	}
	base := below.at(level)
	if base.size == 0 {
		// PowerPoint draws a text that no style gives a size in 18 points.
		base.size = 1800
	}
	return text.over(base), base.size
}

func (s *slideLooks) layoutShape(phType, phIdx string) (*shapeLooks, bool) {
	if s.layout == nil {
		return nil, false
	}
	return s.layout.shapes.onLayout(phType, phIdx)
}

// background is the fill behind the text of the open shape. The colour of the
// slide itself is none.
func (s *slideLooks) background(phType, phIdx string) shade {
	fill := s.shape.fill
	if phType != "" {
		if on, ok := s.layoutShape(phType, phIdx); ok {
			fill = fill.over(on.fill)
		}
		if on, ok := s.master.shapes.onMaster(phType); ok {
			fill = fill.over(on.fill)
		}
	}
	return s.onPage(s.shade(fill, model.Color{}))
}

func (s *slideLooks) onPage(fill shade) shade {
	if fill.said == saidColor && fill.color.Value == s.page.Value {
		return shade{said: saidNone}
	}
	return fill
}

// plain reports whether a text in the colour c, on the background behind, says
// nothing. One is the text colour of the deck. On a background that is not
// recorded so are black and white: which of the two a text has follows from what
// stands behind it, such as a picture or a shape with no text of its own.
func (s *slideLooks) plain(c model.Color, behind shade) bool {
	if body := s.ink(s.master.body.at(0).ink); c.Value == s.text.Value || body.said == saidColor && c.Value == body.color.Value {
		return true
	}
	if behind.said == saidColor {
		return false
	}
	return slices.Contains([]string{"#000000", "#ffffff", s.theme[model.ThemeDark1].Value, s.theme[model.ThemeLight1].Value}, c.Value)
}

// dmlStretch is a stretch of a block's text up to its rune end, and the <a:rPr>
// of its run.
type dmlStretch struct {
	end int
	rPr string
}

// addStretch makes the last stretch longer where the next one has the same
// properties.
func addStretch(out []dmlStretch, end int, rPr string) []dmlStretch {
	if n := len(out); n > 0 && out[n-1].rPr == rPr {
		out[n-1].end = end
		return out
	}
	return append(out, dmlStretch{end, rPr})
}

// run is what a run states itself.
func (s *slideLooks) run(rPr string) dmlText {
	if rPr == "" {
		return dmlText{}
	}
	return s.runs.get(rPr, func() dmlText {
		var t dmlText
		n, _ := parseDMLNode([]byte(rPr))
		t.readRun(n)
		return t
	})
}

// dmlParagraph is a block with what its paragraph says of its look.
type dmlParagraph struct {
	block         *model.Block
	props         string // the <a:pPr>
	phType, phIdx string
	list          *dmlListStyle
	stretches     []dmlStretch
}

// mark records how a paragraph looks.
func (s *slideLooks) mark(p dmlParagraph) {
	var own dmlText
	level := 0
	if p.props != "" {
		// Only the attributes count, and they stand on the element itself.
		dec := xml.NewDecoder(strings.NewReader(p.props))
		if tok, err := dec.Token(); err == nil {
			if t, ok := tok.(xml.StartElement); ok {
				own.align, own.rtl = attrVal(t, "algn"), attrVal(t, "rtl")
				if n, err := strconv.Atoi(attrVal(t, "lvl")); err == nil {
					level = min(max(n, 0), 8)
				}
			}
		}
	}
	s.list = p.list
	inherited, body := s.inherited(p.phType, p.phIdx, level)
	para := own.over(inherited)
	// A heading is large because it is one, and its role says so.
	if p.block.SemanticRole() == model.RoleHeading {
		body = para.size
	}

	whole := model.AppearanceAnnotation{Align: para.alignment()}
	var behind shade
	if s.cell != nil {
		behind = s.onPage(s.cell.shade)
		whole.CellBackground = behind.color
	} else {
		behind = s.background(p.phType, p.phIdx)
		whole.Background = behind.color
	}
	looks := make([]model.Look, 0, len(p.stretches))
	for _, st := range p.stretches {
		text := s.run(st.rPr)
		link := text.link
		text = text.over(para)
		look := model.Look{End: st.end, Size: model.SizeAgainst(float64(text.size) / float64(body))}
		under := behind
		if h := s.shade(text.highlight, model.Color{}); h.said == saidColor {
			under, look.Background = h, h.color
		}
		// A link has the colour of links. A colour that was chosen for a background
		// nobody can tell is left out with it.
		if ink := s.ink(text.ink); ink.said == saidColor && !link && under.said != saidUnknown && !s.plain(ink.color, under) {
			look.Color = ink.color
		}
		looks = append(looks, look)
	}
	p.block.MarkAppearance(whole, looks)
}

// dmlTableStyle is an <a:tblStyle> (ECMA-376-1 §20.1.4.2.26).
type dmlTableStyle struct {
	fill  dmlFill
	parts [tableParts]dmlCellStyle
}

type dmlCellStyle struct{ fill, ink dmlFill }

var dmlTableParts = map[string]tablePart{
	"wholeTbl": partWhole, "firstRow": partFirstRow, "lastRow": partLastRow, "firstCol": partFirstColumn, "lastCol": partLastColumn,
	"band1V": partOddColumns, "band2V": partEvenColumns, "band1H": partOddRows, "band2H": partEvenRows,
	"neCell": partTopRight, "nwCell": partTopLeft, "seCell": partBottomRight, "swCell": partBottomLeft,
}

func readTableStyles(data []byte) map[string]*dmlTableStyle {
	out := map[string]*dmlTableStyle{}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return out // the end, or a malformed rest
		}
		t, ok := tok.(xml.StartElement)
		if !ok || t.Name.Local != "tblStyle" {
			continue
		}
		n, err := readDMLNode(dec, t.Copy(), 0)
		if err != nil {
			return out
		}
		style := &dmlTableStyle{}
		for i := range n.children {
			c := &n.children[i]
			if c.name == "tblBg" {
				style.fill = readDMLFill(c.child("fill")).over(readDMLFill(c))
				continue
			}
			part, ok := dmlTableParts[c.name]
			if !ok {
				continue
			}
			cell := c.child("tcStyle")
			style.parts[part].fill = readDMLFill(cell.child("fill")).over(readDMLFill(cell))
			if text := c.child("tcTxStyle"); text != nil {
				if color, ok := readDMLColor(text); ok && color.known {
					style.parts[part].ink = dmlFill{said: saidColor, color: color}
				}
			}
		}
		out[n.attr("styleId")] = style
	}
}

// dmlTable is what holds for the open table. rows is how many it has, 0 where
// nothing asks.
type dmlTable struct {
	tableOptions
	style *dmlTableStyle
	fill  dmlFill
	rows  int
	// below are the cells that go on in the rows under them, by their column.
	below map[int]cellBelow
}

type cellBelow struct {
	last  int // the last row the cell covers
	text  bool
	color shade
}

// openTable takes the <a:tblPr> at off.
func (s *slideLooks) openTable(n *dmlNode, off int64) {
	on := func(name string) bool { return dmlTrue(n.attr(name)) }
	t := &s.table
	t.tableOptions = tableOptions{
		firstRow: on("firstRow"), lastRow: on("lastRow"), firstColumn: on("firstCol"), lastColumn: on("lastCol"),
		noRowBands: !on("bandRow"), noColumnBands: !on("bandCol"),
	}
	t.fill = readDMLFill(n)
	if id := strings.TrimSpace(n.child("tableStyleId").string()); id != "" {
		t.style = s.deck.tables[id]
		if t.style == nil {
			// PowerPoint knows the style, and the file does not describe it.
			t.fill = t.fill.over(dmlFill{said: saidUnknown})
		}
	}
	if t.lastRow && off >= s.counted {
		var length int
		t.rows, length = tableRows(s.data[off:])
		s.counted = off + int64(length)
	}
}

// string is the text of the element, for the one kind of element whose text
// counts.
func (n *dmlNode) string() string {
	if n == nil {
		return ""
	}
	return n.text
}

// tableRows counts the rows of a table from the <a:tblPr> at the start of rest,
// and says how much of rest it went through. The reader comes to a row without
// knowing whether another follows.
func tableRows(rest []byte) (rows, length int) {
	prefix, _, ok := bytes.Cut(rest[:min(len(rest), 64)], []byte("tblPr"))
	if !ok || !bytes.HasPrefix(prefix, []byte("<")) {
		return 0, 0
	}
	end := "</" + string(prefix[1:])
	table, _, _ := bytes.Cut(rest, []byte(end+"tbl>"))
	return bytes.Count(table, []byte(end+"tr>")), len(table)
}

// dmlCell is the open cell. Its properties stand after its text
// (ECMA-376-1 §21.1.3.16), so its paragraphs wait for them.
type dmlCell struct {
	model.TablePlace
	// mergedAcross and mergedDown say that the cell belongs to one on its left or
	// above it.
	mergedAcross, mergedDown bool
	fill, ink                dmlFill
	shade                    shade
	texts                    []dmlParagraph
	text                     bool
}

// mostWaiting is how many paragraphs of a cell wait for its colour. Past it the
// ones that waited go on without one.
const mostWaiting = 1000

// closeCell marks the texts of the open cell and sends them on. The colour of a
// cell without text goes with the size of the table.
func (s *slideLooks) closeCell(columns int, sizes *format.TableSizes, emit func(*model.Block)) {
	if s == nil || s.cell == nil {
		return
	}
	c, t := s.cell, &s.table
	var style dmlCellStyle
	if t.style != nil {
		for _, part := range t.partsAt(c.Row-1, c.Column-1, c.Row == t.rows, columns > 0 && c.Column-1+c.Columns >= columns) {
			said := t.style.parts[part]
			style.fill, style.ink = said.fill.over(style.fill), said.ink.over(style.ink)
		}
		style.fill = style.fill.over(t.style.fill)
	}
	c.ink = style.ink
	c.shade = s.shade(c.fill.over(style.fill).over(t.fill), model.Color{})
	s.sendCell(emit)
	s.cell = nil

	above, covered := t.below[c.Column]
	covered = covered && c.mergedDown && c.Row <= above.last
	switch {
	case c.mergedAcross:
		return // the cell to the left spans it
	case covered && above.text:
		return
	case covered:
		c.shade = above.color
	case c.Rows > 1:
		if t.below == nil {
			t.below = map[int]cellBelow{}
		}
		t.below[c.Column] = cellBelow{c.Row + c.Rows - 1, c.text, c.shade}
	}
	if fill := s.onPage(c.shade); !c.text && sizes != nil && fill.said == saidColor {
		sizes.Blank(c.Row, c.Column, c.Columns, fill.color)
	}
}

// sendCell marks the paragraphs that wait and sends them on.
func (s *slideLooks) sendCell(emit func(*model.Block)) {
	for _, p := range s.cell.texts {
		s.mark(p)
		emit(p.block)
	}
	s.cell.texts = nil
}

// openCell begins a cell. A cell inside another is none of a table's, so the
// outer one goes on as it stands.
func (s *slideLooks) openCell(at model.TablePlace, t xml.StartElement, emit func(*model.Block)) {
	if s == nil {
		return
	}
	if s.cell != nil {
		s.sendCell(emit)
	}
	s.cell = &dmlCell{TablePlace: at, mergedAcross: dmlTrue(attrVal(t, "hMerge")), mergedDown: dmlTrue(attrVal(t, "vMerge"))}
}

// send marks a paragraph and sends it on, or lets it wait for the end of its
// cell.
func (s *slideLooks) send(p dmlParagraph, emit func(*model.Block)) {
	if s == nil {
		emit(p.block)
		return
	}
	if s.cell == nil {
		s.mark(p)
		emit(p.block)
		return
	}
	s.cell.text = true
	if len(s.cell.texts) >= mostWaiting {
		s.cell.shade = shade{said: saidUnknown}
		s.sendCell(emit)
	}
	s.cell.texts = append(s.cell.texts, p)
}
