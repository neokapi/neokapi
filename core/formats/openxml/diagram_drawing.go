// The finished drawing of a SmartArt graphic. A package stores the text of such a
// graphic twice: in the data part, where the reader takes it from, and in a
// drawing part, which holds the laid-out shapes that Word, PowerPoint and Excel
// show until a person edits the graphic ([MS-ODRAWXML]). The writer puts each
// paragraph it changes in the data into the drawing as well, so both hold the
// same words.

package openxml

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/xmlesc"
)

// updateDiagramDrawings adds to contents the drawing of every SmartArt graphic
// whose data has changed there. original returns a part as the package holds it,
// or nil for a part it does not hold. A drawing with new text has the same entry
// in translated as its data.
func updateDiagramDrawings(info *containerInfo, contents map[string][]byte, translated map[string]bool, original func(part string) ([]byte, error)) error {
	for data, after := range contents {
		if info.partTypes[data] != relTypeDiagramData {
			continue
		}
		before, err := original(data)
		if err != nil {
			return err
		}
		if bytes.Equal(before, after) {
			continue
		}
		part := info.diagramDrawing(data, before)
		if part == "" {
			continue
		}
		drawing, err := original(part)
		if err != nil {
			return err
		}
		updated, err := updateDiagramDrawing(before, after, drawing)
		if err != nil {
			return err
		}
		if !bytes.Equal(updated, drawing) {
			contents[part] = updated
			translated[part] = translated[data]
		}
	}
	return nil
}

// diagramDrawing returns the drawing part of a SmartArt data part, or "" when
// there is none. The data refers to it by the id of a relationship, and that
// relationship is one of the part that holds the graphic.
func (info *containerInfo) diagramDrawing(data string, content []byte) string {
	id := diagramDrawingID(content)
	if id == "" {
		return ""
	}
	for _, rels := range info.relationships {
		if !slices.ContainsFunc(rels, func(r relationship) bool {
			return r.Type == relTypeDiagramData && r.Part == data
		}) {
			continue
		}
		for _, r := range rels {
			if r.ID == id && r.Type == relTypeDiagramDrawing {
				return r.Part
			}
		}
	}
	return ""
}

// diagramDrawingID reads the relId of a data part's <dsp:dataModelExt>.
func diagramDrawingID(data []byte) string {
	d := newRawDecoder(data)
	for {
		tok, err := d.Token()
		if err != nil {
			return ""
		}
		if t, ok := tok.(xml.StartElement); ok && t.Name.Local == "dataModelExt" {
			return attrVal(t, "relId")
		}
	}
}

// updateDiagramDrawing returns drawing with the text of every paragraph that
// differs between the two forms of its data part. The bytes around those
// paragraphs' text stay, and so does a drawing whose shapes do not match the
// data.
func updateDiagramDrawing(before, after, drawing []byte) ([]byte, error) {
	was, err := readDiagramData(before)
	if err != nil {
		return nil, err
	}
	is, err := readDiagramData(after)
	if err != nil {
		return nil, err
	}
	shapes, err := readDiagramShapes(drawing)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	at := int64(0)
	for _, shape := range shapes {
		old, now := was.shownIn(shape.id), is.shownIn(shape.id)
		if len(old) != len(shape.paras) || len(now) != len(shape.paras) {
			continue
		}
		for i, para := range shape.paras {
			if now[i].equal(old[i]) || para.start < 0 {
				continue
			}
			out.Write(drawing[at:para.start])
			out.WriteString(drawnDiagramText(old[i], now[i], para))
			at = para.end
		}
	}
	out.Write(drawing[at:])
	return out.Bytes(), nil
}

// diagramPara is one <a:p> of a data part or of a drawing: its children that hold
// text, from the first to the last, and the span they take in the part. start is
// -1 for a paragraph with none.
type diagramPara struct {
	children   []diagramChild
	start, end int64
}

// diagramChild is a run, or any other child of a paragraph that has a place in
// its text, such as a line break.
type diagramChild struct {
	run  bool
	raw  string
	rPr  string
	text string
}

func (p diagramPara) equal(q diagramPara) bool {
	return slices.EqualFunc(p.children, q.children, func(a, b diagramChild) bool {
		return a.run == b.run && a.rPr == b.rPr && a.text == b.text && (a.run || a.raw == b.raw)
	})
}

func (p diagramPara) runs() []diagramChild {
	return slices.DeleteFunc(slices.Clone(p.children), func(c diagramChild) bool { return !c.run })
}

// diagramData is what a data part states about its text: the paragraphs of each
// point, and for each shape the points it shows, in order.
type diagramData struct {
	paras map[string][]diagramPara
	shown map[string][]diagramLink
}

type diagramLink struct {
	point string
	order int
}

// shownIn returns the paragraphs the shape with this id shows.
func (d *diagramData) shownIn(shape string) []diagramPara {
	var out []diagramPara
	for _, link := range d.shown[shape] {
		out = append(out, d.paras[link.point]...)
	}
	return out
}

// readDiagramData reads the points of a data part and its "presentation of"
// connections, which lead from a point to a shape (ECMA-376-1 §21.4).
func readDiagramData(data []byte) (*diagramData, error) {
	out := &diagramData{paras: map[string][]diagramPara{}, shown: map[string][]diagramLink{}}
	point := ""
	err := walkDiagram(data, func(t xml.StartElement) {
		switch t.Name.Local {
		case "pt":
			point = attrVal(t, "modelId")
		case "cxn":
			if attrVal(t, "type") != "presOf" {
				return
			}
			order, _ := strconv.Atoi(attrVal(t, "destOrd"))
			shape := attrVal(t, "destId")
			out.shown[shape] = append(out.shown[shape], diagramLink{point: attrVal(t, "srcId"), order: order})
		}
	}, func(p diagramPara) {
		out.paras[point] = append(out.paras[point], p)
	})
	for _, links := range out.shown {
		slices.SortStableFunc(links, func(a, b diagramLink) int { return cmp.Compare(a.order, b.order) })
	}
	return out, err
}

// diagramShape is a shape of a drawing part. Its id is that of a point in the
// data.
type diagramShape struct {
	id    string
	paras []diagramPara
}

func readDiagramShapes(drawing []byte) ([]diagramShape, error) {
	var shapes []diagramShape
	err := walkDiagram(drawing, func(t xml.StartElement) {
		if t.Name.Local == "sp" {
			shapes = append(shapes, diagramShape{id: attrVal(t, "modelId")})
		}
	}, func(p diagramPara) {
		if n := len(shapes); n > 0 {
			shapes[n-1].paras = append(shapes[n-1].paras, p)
		}
	})
	return shapes, err
}

// walkDiagram calls open for each start tag of a part and para for each DrawingML
// paragraph in it.
func walkDiagram(data []byte, open func(xml.StartElement), para func(diagramPara)) error {
	d := newRawDecoder(data)
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		t, ok := tok.(xml.StartElement)
		switch {
		case !ok:
		case t.Name.Local == "p" && isDMLNamespace(t.Name.Space):
			p, err := readDiagramPara(d)
			if err != nil {
				return err
			}
			para(p)
		default:
			open(t)
		}
	}
}

// readDiagramPara reads the content of a paragraph whose start tag d has just
// returned, through its end tag.
func readDiagramPara(d *rawDecoder) (diagramPara, error) {
	p := diagramPara{start: -1, end: -1}
	for {
		tok, err := d.Token()
		if err != nil {
			return p, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			start := d.Offset()
			raw, err := captureRawElement(d, t)
			if err != nil {
				return p, err
			}
			child := diagramChild{raw: raw}
			switch t.Name.Local {
			case "pPr", "endParaRPr":
				continue
			case "r":
				if child, err = readDiagramRun(raw); err != nil {
					return p, err
				}
			}
			p.children = append(p.children, child)
			p.start, p.end = spanGrow(p.start, start, d.EndOffset())
		case xml.EndElement:
			return p, nil
		}
	}
}

// readDiagramRun reads the properties and the text of a captured <a:r>.
func readDiagramRun(raw string) (diagramChild, error) {
	run := diagramChild{run: true, raw: raw}
	d := newRawDecoderString(raw)
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return run, nil
		}
		if err != nil {
			return run, err
		}
		t, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch t.Name.Local {
		case "rPr":
			if run.rPr, err = captureRawElement(d, t); err != nil {
				return run, err
			}
		case "t":
			text, err := readCharData(d)
			if err != nil {
				return run, err
			}
			run.text += text
		}
	}
}

// drawnDiagramText returns the text of a paragraph as the drawing writes it. The
// words come from the data, and the properties from the drawing, which holds the
// size and the font each run was laid out with.
func drawnDiagramText(old, now, drawn diagramPara) string {
	var out strings.Builder
	oldRuns, drawnRuns := old.runs(), drawn.runs()
	runs, others := 0, 0
	for _, child := range now.children {
		if !child.run {
			out.WriteString(drawnDiagramChild(old, drawn, child, others))
			others++
			continue
		}
		out.WriteString(`<a:r>`)
		out.WriteString(drawnRunProps(oldRuns, drawnRuns, child, runs))
		out.WriteString(`<a:t>` + xmlesc.Text(child.text) + `</a:t></a:r>`)
		runs++
	}
	return out.String()
}

// drawnDiagramChild returns the drawing's own form of a line break or another
// child without a run, when the data has the same one at the same place as
// before, and the form in the data otherwise.
func drawnDiagramChild(old, drawn diagramPara, child diagramChild, n int) string {
	at := func(p diagramPara) (diagramChild, bool) {
		others := slices.DeleteFunc(slices.Clone(p.children), func(c diagramChild) bool { return c.run })
		if n >= len(others) {
			return diagramChild{}, false
		}
		return others[n], true
	}
	was, ok := at(old)
	if !ok || was.raw != child.raw {
		return child.raw
	}
	if form, ok := at(drawn); ok && rawElementName(form.raw) == rawElementName(child.raw) {
		return form.raw
	}
	return child.raw
}

// drawnRunProps returns the <a:rPr> of the drawing for a run of the data. The run
// takes the properties of the run it continues: the nearest one that had the same
// properties in the data, or the one at its place. Bold, italic and the like
// follow the data where they differ from that run.
func drawnRunProps(old, drawn []diagramChild, run diagramChild, n int) string {
	if len(old) == 0 || len(drawn) == 0 {
		return run.rPr
	}
	from := min(n, len(old)-1)
	for i, o := range old {
		same, have := o.rPr == run.rPr, old[from].rPr == run.rPr
		if same && (!have || max(i-n, n-i) < max(from-n, n-from)) {
			from = i
		}
	}
	rPr := drawn[runAt(drawn, textBefore(old, from))].rPr
	want := namedDMLProps(run.rPr)
	if sameNamed(want, namedDMLProps(old[from].rPr)) {
		return rPr
	}
	if rPr == "" {
		return run.rPr
	}
	return reconcileDMLRPr(rPr, want)
}

// textBefore is the number of bytes of text ahead of run n.
func textBefore(runs []diagramChild, n int) int {
	size := 0
	for _, r := range runs[:n] {
		size += len(r.text)
	}
	return size
}

// runAt returns the run that holds the byte of text at offset, or the last one.
func runAt(runs []diagramChild, offset int) int {
	for i, r := range runs {
		if offset < len(r.text) {
			return i
		}
		offset -= len(r.text)
	}
	return len(runs) - 1
}

// namedDMLProps returns the formatting an <a:rPr> states in the attributes the
// model has codes for.
func namedDMLProps(rPr string) map[string]bool {
	named := map[string]bool{}
	attrs, ok := scanRawAttrs([]byte(rPr))
	if !ok {
		return named
	}
	var props runProps
	for _, a := range attrs {
		applyDMLRunPropAttr(&props, a.name, rPr[a.valueStart:a.valueEnd])
	}
	named[TypeBold] = props.bold
	named[TypeItalic] = props.italic
	named[TypeUnderline] = props.underline != ""
	named[TypeStrikethrough] = props.strike
	named[TypeSuperscript] = props.vertAlign == "superscript"
	named[TypeSubscript] = props.vertAlign == "subscript"
	return named
}

func sameNamed(a, b map[string]bool) bool {
	for _, name := range []string{TypeBold, TypeItalic, TypeUnderline, TypeStrikethrough, TypeSuperscript, TypeSubscript} {
		if a[name] != b[name] {
			return false
		}
	}
	return true
}
