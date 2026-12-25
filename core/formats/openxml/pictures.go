package openxml

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
	"github.com/neokapi/neokapi/core/xmlesc"
)

// The pictures of a document, each at the place it stands. The markup of a
// picture is the same in the three kinds of document, inside an element of their
// own (ECMA-376-1 §20.2.2.5, pic). What differs is what its place is told by: a
// run of a paragraph, its turn among the shapes of a slide, or a cell of a sheet.

// foundPicture is a picture as the markup states it, before its relationship is
// looked up.
type foundPicture struct {
	// embed and link are the ids of the relationships it is found by.
	embed, link string
	text        string
	// cx and cy are its size in EMU.
	cx, cy float64
	crop   model.Crop
	// shape is a shape that is filled with a picture, and holds a text as well.
	shape bool
	// phType and phIdx name the placeholder of a layout it stands in, which gives
	// its size where the picture gives none.
	placeholder   bool
	phType, phIdx string
	// col and row are the cell it begins in, from 0, where placed is set.
	placed   bool
	col, row int
	// end is where its end tag begins in the markup.
	end int64
}

// emuPerPixel is how many EMU a pixel of 1/96 inch has.
const emuPerPixel = 9525

// openPicture is a picture or a shape whose element is open.
type openPicture struct {
	foundPicture
	depth  int
	hidden bool
	// props is set inside the element's own properties, where a fill is the
	// shape's.
	props  bool
	hasExt bool
}

// pictureScan reads the pictures out of markup.
type pictureScan struct {
	found []foundPicture
	open  *openPicture
	depth int
	// groups are the open groups, each with how much larger it shows what is in
	// it.
	groups []*pictureGroup
	// skip is the depth of an element whose content is read elsewhere or shown to
	// nobody.
	skip int
	// choices are the open mc:AlternateContent elements, each with how many
	// pictures were found before it.
	choices []int
	// cell is where the anchor of a sheet begins, and its size where it states
	// one.
	anchor struct {
		open, placed bool
		col, row     int
		cx, cy       float64
	}
	inFrom bool
	number *int
	inline wordDrawing
	// boxes are the open text boxes, each with the shape it is in. A picture in one
	// is a picture of its own.
	boxes []pictureBox
}

// wordDrawing is the size of a Word drawing, and what it says about itself.
type wordDrawing struct {
	cx, cy float64
	text   string
	hidden bool
}

type pictureBox struct {
	open   *openPicture
	inline wordDrawing
	depth  int
}

type pictureGroup struct {
	groupTransform
	depth int
	props bool
}

// scanPictures returns the pictures of data, which is a part or a piece of one, in
// the order their elements end. Markup that cannot be read ends the scan, because
// the parser of the part reports it.
func scanPictures(data []byte) []foundPicture {
	if !bytes.Contains(data, []byte("blip")) && !bytes.Contains(data, []byte("imagedata")) {
		return nil
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	s := &pictureScan{}
	for {
		at := d.InputOffset()
		tok, err := d.RawToken()
		if err != nil {
			return s.found
		}
		switch t := tok.(type) {
		case xml.StartElement:
			s.depth++
			if s.skip == 0 {
				s.start(t)
			}
		case xml.EndElement:
			if s.skip == 0 {
				s.end(t.Name.Local, at)
			}
			if s.skip == s.depth {
				s.skip = 0
			}
			s.depth--
		case xml.CharData:
			if s.number != nil {
				if n, err := strconv.Atoi(strings.TrimSpace(string(t))); err == nil && n >= 0 {
					*s.number = n
				}
			}
		}
	}
}

func (s *pictureScan) start(t xml.StartElement) {
	switch t.Name.Local {
	case "txbxContent":
		// The paragraphs of a box with a text are blocks of their own, with their
		// own pictures, and a marker stands here for each. The others are here.
		s.boxes = append(s.boxes, pictureBox{s.open, s.inline, s.depth})
		s.open, s.inline = nil, wordDrawing{}
	case "AlternateContent":
		s.choices = append(s.choices, len(s.found))
	case "Fallback":
		// It says the same as the choice before it, for a program that does not
		// know that one. The preview of an embedded object stands only here.
		if n := len(s.choices); n > 0 && len(s.found) > s.choices[n-1] {
			s.skip = s.depth
		}
	case "twoCellAnchor", "oneCellAnchor", "absoluteAnchor":
		s.anchor.open, s.anchor.placed, s.anchor.cx, s.anchor.cy = true, false, 0, 0
	case "from":
		s.inFrom, s.anchor.placed = s.anchor.open, s.anchor.open
	case "col":
		if s.inFrom {
			s.number = &s.anchor.col
		}
	case "row":
		if s.inFrom {
			s.number = &s.anchor.row
		}
	case "extent":
		s.inline.cx, s.inline.cy = emuAttr(t, "cx"), emuAttr(t, "cy")
	case "docPr":
		s.inline.text, s.inline.hidden = pictureText(t), dmlTrue(attrVal(t, "hidden"))
	case "grpSp", "wgp", "wpc":
		s.groups = append(s.groups, &pictureGroup{depth: s.depth})
	case "grpSpPr":
		if n := len(s.groups); n > 0 && s.depth == s.groups[n-1].depth+1 {
			s.groups[n-1].props = true
		}
	case "pic", "sp", "wsp":
		if s.open == nil {
			s.open = &openPicture{depth: s.depth}
			s.open.shape = t.Name.Local != "pic"
		}
	case "shape", "rect", "roundrect", "oval":
		// VML, which Word wrote before it had DrawingML and still reads.
		if s.open == nil {
			s.open = &openPicture{depth: s.depth}
			s.open.text = attrVal(t, "alt")
			s.open.cx, s.open.cy = vmlSize(attrVal(t, "style"))
		}
	default:
		s.within(t)
	}
}

// within reads an element that describes the open picture or the open group.
func (s *pictureScan) within(t xml.StartElement) {
	if n := len(s.groups); n > 0 && s.groups[n-1].props {
		s.groups[n-1].capture(t)
	}
	o := s.open
	if o == nil {
		if t.Name.Local == "ext" && s.anchor.open {
			s.anchor.cx, s.anchor.cy = emuAttr(t, "cx"), emuAttr(t, "cy")
		}
		return
	}
	switch t.Name.Local {
	case "cNvPr":
		o.text = pictureText(t)
		o.hidden = dmlTrue(attrVal(t, "hidden"))
	case "ph":
		o.placeholder, o.phType, o.phIdx = true, attrVal(t, "type"), attrVal(t, "idx")
	case "spPr":
		o.props = true
	case "blip":
		if o.embed == "" && o.link == "" && (!o.shape || o.props) {
			o.embed, o.link = relAttr(t, "embed"), relAttr(t, "link")
		}
	case "imagedata":
		if o.embed == "" && o.link == "" {
			o.embed, o.link = relAttr(t, "id"), relAttr(t, "href")
			o.text = cmp.Or(o.text, attrVal(t, "title"))
		}
	case "srcRect":
		// A rectangle that reaches past the picture crops nothing on that side.
		share := func(name string) float64 { return max(emuAttr(t, name)/100_000, 0) }
		o.crop = model.Crop{Left: share("l"), Top: share("t"), Right: share("r"), Bottom: share("b")}
	case "ext":
		if o.props && !o.hasExt && attrVal(t, "cx") != "" {
			o.cx, o.cy, o.hasExt = emuAttr(t, "cx"), emuAttr(t, "cy"), true
		}
	}
}

func (s *pictureScan) end(name string, offset int64) {
	switch name {
	case "AlternateContent":
		if n := len(s.choices); n > 0 {
			s.choices = s.choices[:n-1]
		}
	case "from":
		s.inFrom = false
	case "col", "row":
		s.number = nil
	case "twoCellAnchor", "oneCellAnchor", "absoluteAnchor":
		s.anchor.open = false
	case "drawing":
		s.inline = wordDrawing{}
	case "grpSpPr":
		if n := len(s.groups); n > 0 {
			s.groups[n-1].props = false
		}
	case "spPr":
		if s.open != nil {
			s.open.props = false
		}
	}
	if n := len(s.boxes); n > 0 && s.boxes[n-1].depth == s.depth {
		s.open, s.inline = s.boxes[n-1].open, s.boxes[n-1].inline
		s.boxes = s.boxes[:n-1]
	}
	if n := len(s.groups); n > 0 && s.groups[n-1].depth == s.depth {
		s.groups = s.groups[:n-1]
	}
	if s.open != nil && s.open.depth == s.depth {
		s.close(offset)
	}
}

// close adds the open picture, where it is one that the document shows.
func (s *pictureScan) close(offset int64) {
	o := s.open
	s.open = nil
	if o.hidden || s.inline.hidden || o.embed == "" && o.link == "" {
		return
	}
	p := o.foundPicture
	p.text = cmp.Or(s.inline.text, p.text)
	if o.hasExt {
		for _, g := range slices.Backward(s.groups) {
			if _, _, w, h, ok := g.apply(0, 0, p.cx, p.cy); ok {
				p.cx, p.cy = w, h
			}
		}
	} else if p.cx == 0 && len(s.groups) == 0 {
		p.cx, p.cy = cmp.Or(s.inline.cx, s.anchor.cx), cmp.Or(s.inline.cy, s.anchor.cy)
	}
	if s.anchor.open && s.anchor.placed {
		p.placed, p.col, p.row = true, s.anchor.col, s.anchor.row
	}
	p.end = offset
	s.found = append(s.found, p)
}

// pictureText is what an element says that a picture shows: its description, or
// else its title.
func pictureText(t xml.StartElement) string {
	return cmp.Or(strings.TrimSpace(attrVal(t, "descr")), strings.TrimSpace(attrVal(t, "title")))
}

// emuAttr is a number of the markup, or 0 where it is none.
func emuAttr(t xml.StartElement, name string) float64 {
	v, err := strconv.ParseInt(attrVal(t, name), 10, 64)
	if err != nil {
		return 0
	}
	return float64(v)
}

// relAttr is the id of a relationship, which an attribute of that namespace holds
// under whatever prefix the part gives it. An element has an "id" of its own too.
func relAttr(t xml.StartElement, name string) string {
	for _, a := range t.Attr {
		if a.Name.Local == name && a.Name.Space != "" && a.Name.Space != "o" {
			return a.Value
		}
	}
	return ""
}

var vmlLengthRE = regexp.MustCompile(`(?:^|;)\s*(width|height)\s*:\s*([0-9.]+)(pt|in|cm|mm|px)`)

// vmlSize is the size a VML style states, in EMU.
func vmlSize(style string) (cx, cy float64) {
	unit := map[string]float64{"pt": 12_700, "in": 914_400, "cm": 360_000, "mm": 36_000, "px": emuPerPixel}
	for _, m := range vmlLengthRE.FindAllStringSubmatch(style, -1) {
		v, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			continue
		}
		if m[1] == "width" {
			cx = v * unit[m[3]]
		} else {
			cy = v * unit[m[3]]
		}
	}
	return cx, cy
}

// picture is f as the document shows it, by the relationships of its part. It
// returns false for a picture whose relationship the package does not hold.
func (f foundPicture) picture(rels map[string]relationship) (model.Picture, bool) {
	p := model.Picture{Text: f.text, Crop: f.crop, Width: pixels(f.cx), Height: pixels(f.cy)}
	if f.placed {
		p.Row, p.Column = f.row+1, f.col+1
	}
	if p.Width == 0 || p.Height == 0 {
		p.Width, p.Height = 0, 0
	}
	// A picture can be linked and embedded, and the document then holds a copy.
	if rel, ok := rels[f.embed]; ok && rel.Part != "" {
		p.Part = rel.Part
		return p, true
	}
	for _, id := range []string{f.link, f.embed} {
		if rel, ok := rels[id]; ok && rel.Target != "" {
			p.Address = rel.Target
			return p, true
		}
	}
	return p, false
}

func pixels(emu float64) int {
	px := math.Round(emu / emuPerPixel)
	if px < 1 || px > model.MostPicturePixels {
		return 0
	}
	return int(px)
}

// OpenPicture implements format.PictureOpener.
func (*Reader) OpenPicture(doc *model.RawDocument, part string) (io.ReadCloser, error) {
	zr, err := format.OpenZipDocument(doc, "openxml")
	if err != nil {
		return nil, err
	}
	f := zipFileByName(zr, part)
	if f == nil || f.FileInfo().IsDir() {
		return nil, fs.ErrNotExist
	}
	return safeio.DefaultZipLimits.OpenEntry(f)
}

// pictureParts sends pictures into a stream, each on a part of its own. A nil one
// sends none.
type pictureParts struct {
	count int
	emit  func(*model.Part)
}

func (s *pictureParts) send(p model.Picture) {
	s.count++
	s.emit(&model.Part{Type: model.PartMedia, Resource: model.NewPictureMedia(fmt.Sprintf("picture%d", s.count), p)})
}

// drawnPictures are the pictures in the markup of a run, as the parser captured
// it.
func (p *wmlParser) drawnPictures(raw string) []model.Picture {
	if !strings.Contains(raw, "blip") && !strings.Contains(raw, "imagedata") {
		return nil
	}
	captioned := map[string]bool{}
	// The value of an attribute that became a block has a marker in its place,
	// which no decoder reads.
	raw = drawingMarkerRE.ReplaceAllStringFunc(raw, func(marker string) string {
		text := p.drawingPropText[drawingMarkerRE.FindStringSubmatch(marker)[2]]
		captioned[strings.TrimSpace(text)] = true
		return xmlesc.Attr(text)
	})
	var out []model.Picture
	for _, f := range scanPictures([]byte(raw)) {
		if pic, ok := f.picture(p.rels); ok {
			pic.Captioned = pic.Text != "" && captioned[pic.Text]
			out = append(out, pic)
		}
	}
	return out
}

// sendPicturesOf sends the pictures in the text of a block that went before.
func (p *wmlParser) sendPicturesOf(block *model.Block) {
	if p.pictures == nil {
		return
	}
	for _, r := range block.SourceRuns() {
		if r.Ph == nil || r.Ph.Type != TypeImage {
			continue
		}
		for _, pic := range p.drawnPictures(r.Ph.Data) {
			pic.At, pic.Code = model.PictureInText, r.Ph.ID
			p.pictures.send(pic)
		}
	}
}

// sendPicturesAlone sends the pictures of a paragraph that has no text, and no
// block either.
func (p *wmlParser) sendPicturesAlone(raw string) {
	if p.pictures == nil {
		return
	}
	for _, pic := range p.drawnPictures(raw) {
		pic.At = model.PictureBelow
		if p.cellDepth > 0 && p.group != nil {
			pic.Row, pic.Column = p.row, p.cellCol+1
		}
		p.pictures.send(pic)
	}
}

// slidePictures sends the pictures of a slide among its texts. The order of the
// shapes is the order they are painted in, and a picture behind everything comes
// first. So one that comes before the first text of its slide follows that text,
// and the slide before it ends with its own.
type slidePictures struct {
	to *pictureParts
	// slide is the number of the slide in the show.
	slide int
	// found are the pictures the parser has not come to, and held the ones that
	// wait for the first text.
	found []foundPicture
	held  []model.Picture
	begun bool
}

func (s *slidePictures) read(slide []byte) {
	if s != nil {
		s.found = scanPictures(slide)
	}
}

// of is the picture of the shape that ends at end, which is after every shape asked
// for before. A picture that ended earlier is in no shape the parser comes to, and
// is passed for good.
func (s *slidePictures) of(end int64) (foundPicture, bool) {
	i := 0
	for i < len(s.found) && s.found[i].end < end {
		i++
	}
	if s.found = s.found[i:]; len(s.found) == 0 || s.found[0].end != end {
		return foundPicture{}, false
	}
	f := s.found[0]
	s.found = s.found[1:]
	return f, true
}

// text says that a text of the slide went before.
func (s *slidePictures) text() {
	if s == nil {
		return
	}
	s.begun = true
	for _, pic := range s.held {
		s.to.send(pic)
	}
	s.held = nil
}

// rest sends the pictures of a slide that has no text.
func (s *slidePictures) rest() {
	if s == nil {
		return
	}
	for _, pic := range s.held {
		pic.Slide = s.slide
		s.to.send(pic)
	}
}

// sendPicture sends the picture of the shape whose end tag was read last. A slide
// says what a picture shows in a text of its own, which came right before.
func (p *dmlParser) sendPicture(end int64) {
	s := p.pictures
	if s == nil {
		return
	}
	f, ok := s.of(end)
	if !ok {
		return
	}
	if f.cx == 0 && f.placeholder {
		if box, ok := p.placeholders.resolve(p.partPath, f.phType, f.phIdx); ok {
			f.cx, f.cy = float64(box.cx), float64(box.cy)
		}
	}
	pic, ok := f.picture(p.rels)
	if !ok {
		return
	}
	pic.At, pic.Captioned = model.PictureBelow, pic.Text != ""
	if pic.Captioned && !f.shape {
		pic.At = model.PictureAbove
	}
	if !s.begun {
		s.held = append(s.held, pic)
		return
	}
	s.to.send(pic)
}

// sheetPictures sends the pictures of a sheet among its cells. Each comes after
// the cell it begins in, or after the last one before it where that cell has no
// text, so whoever reads some of the sheet gets the pictures of that stretch.
type sheetPictures struct {
	to    *pictureParts
	left  []model.Picture
	begun bool
}

// readSheetPictures reads the pictures of a worksheet from the drawing it names,
// or none.
func readSheetPictures(info *containerInfo, sheet string, open func(part string) []byte, to *pictureParts) *sheetPictures {
	drawing := info.related(sheet, relTypeDrawing)
	if to == nil || drawing == "" {
		return nil
	}
	s := &sheetPictures{to: to}
	rels := relsByID(info, partRelsPath(drawing))
	for _, f := range scanPictures(open(drawing)) {
		if pic, ok := f.picture(rels); ok {
			pic.At = model.PictureBelow
			s.left = append(s.left, pic)
		}
	}
	slices.SortStableFunc(s.left, func(a, b model.Picture) int {
		return cmp.Or(cmp.Compare(a.Row, b.Row), cmp.Compare(a.Column, b.Column))
	})
	return s
}

// before sends what stands before a block, once the sheet has a cell for it to
// come after.
func (s *sheetPictures) before(block *model.Block) {
	if s == nil {
		return
	}
	st, ok := block.Structure()
	if !ok || st == nil || st.Cell == nil {
		return
	}
	for s.begun && len(s.left) > 0 {
		pic := s.left[0]
		if pic.Row == 0 || pic.Row > st.Cell.Row || pic.Row == st.Cell.Row && pic.Column >= st.Cell.Column {
			break
		}
		s.to.send(pic)
		s.left = s.left[1:]
	}
	s.begun = true
}

// rest sends the pictures after the last cell.
func (s *sheetPictures) rest() {
	if s == nil {
		return
	}
	for _, pic := range s.left {
		s.to.send(pic)
	}
	s.left = nil
}
