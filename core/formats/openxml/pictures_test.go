package openxml

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

const (
	pictureNS = `xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
		`xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
		`xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture" ` +
		`xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006" ` +
		`xmlns:v="urn:schemas-microsoft-com:vml" xmlns:o="urn:schemas-microsoft-com:office:office" ` +
		`xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" ` +
		`xmlns:wps="http://schemas.microsoft.com/office/word/2010/wordprocessingShape" ` +
		`xmlns:wpg="http://schemas.microsoft.com/office/word/2010/wordprocessingGroup" ` +
		`xmlns:xdr="http://schemas.openxmlformats.org/drawingml/2006/spreadsheetDrawing" ` +
		`xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" `
	relNS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
)

// pictureRels are a part's relationships: "id type target", and a "!" before a
// target outside the package.
func pictureRels(rels ...string) string {
	var b strings.Builder
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for _, r := range rels {
		f := strings.Fields(r)
		mode := ""
		if t, ok := strings.CutPrefix(f[2], "!"); ok {
			f[2], mode = t, ` TargetMode="External"`
		}
		fmt.Fprintf(&b, `<Relationship Id="%s" Type="%s%s" Target="%s"%s/>`, f[0], relNS, f[1], f[2], mode)
	}
	b.WriteString(`</Relationships>`)
	return b.String()
}

func pictureTypes(overrides ...string) string {
	var b strings.Builder
	b.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/>`)
	for _, o := range overrides {
		f := strings.Fields(o)
		fmt.Fprintf(&b, `<Override PartName="/%s" ContentType="application/vnd.openxmlformats-officedocument.%s+xml"/>`, f[0], f[1])
	}
	b.WriteString(`</Types>`)
	return b.String()
}

// wordPictures is a Word file with body, and the pictures rPic and rTwo (embedded)
// and rWeb (linked).
func wordPictures(t *testing.T, body string) []byte {
	return zipBytes(t, [][2]string{
		{"[Content_Types].xml", pictureTypes("word/document.xml wordprocessingml.document.main")},
		{"_rels/.rels", pictureRels("rId1 officeDocument word/document.xml")},
		{"word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` + pictureNS + `><w:body>` + body + `</w:body></w:document>`},
		{"word/_rels/document.xml.rels", pictureRels("rPic image media/pier.png", "rTwo image media/boat.png", "rWeb image !https://example.com/pier.png")},
		{"word/media/pier.png", "pier"}, {"word/media/boat.png", "boat"},
	})
}

// deckPictures is a deck of two slides: one with a text, and one with shapes on it.
func deckPictures(t *testing.T, shapes string) []byte {
	slide := func(shapes string) string {
		return `<p:sld ` + pictureNS + `><p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/></p:nvGrpSpPr><p:grpSpPr/>` + shapes + `</p:spTree></p:cSld></p:sld>`
	}
	return zipBytes(t, [][2]string{
		{"[Content_Types].xml", pictureTypes("ppt/presentation.xml presentationml.presentation.main", "ppt/slides/slide1.xml presentationml.slide", "ppt/slides/slide2.xml presentationml.slide",
			"ppt/slideLayouts/slideLayout1.xml presentationml.slideLayout")},
		{"_rels/.rels", pictureRels("rId1 officeDocument ppt/presentation.xml")},
		{"ppt/presentation.xml", `<p:presentation ` + pictureNS + `><p:sldIdLst><p:sldId id="257" r:id="rId2"/><p:sldId id="256" r:id="rId1"/></p:sldIdLst><p:sldSz cx="9144000" cy="6858000"/></p:presentation>`},
		{"ppt/_rels/presentation.xml.rels", pictureRels("rId1 slide slides/slide1.xml", "rId2 slide slides/slide2.xml")},
		{"ppt/slides/slide1.xml", slide(shapes)},
		{"ppt/slides/slide2.xml", slide(`<p:sp><p:txBody><a:bodyPr/><a:p><a:r><a:t>Welcome</a:t></a:r></a:p></p:txBody></p:sp>`)},
		{"ppt/slides/_rels/slide1.xml.rels", pictureRels("rPic image ../media/pier.png", "rTwo image ../media/boat.png", "rLayout slideLayout ../slideLayouts/slideLayout1.xml")},
		{"ppt/slideLayouts/slideLayout1.xml", `<p:sldLayout ` + pictureNS + `><p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/></p:nvGrpSpPr><p:grpSpPr/>` +
			`<p:sp><p:nvSpPr><p:cNvPr id="5" name="Picture Placeholder"/><p:cNvSpPr/><p:nvPr><p:ph type="pic" idx="13"/></p:nvPr></p:nvSpPr>` +
			`<p:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="1905000" cy="952500"/></a:xfrm></p:spPr></p:sp></p:spTree></p:cSld></p:sldLayout>`},
		{"ppt/media/pier.png", "pier"}, {"ppt/media/boat.png", "boat"},
	})
}

// sheetPictureFile is a workbook of one sheet with rows, and anchors in its
// drawing.
func sheetPictureFile(t *testing.T, rows, anchors string) []byte {
	return zipBytes(t, [][2]string{
		{"[Content_Types].xml", pictureTypes("xl/workbook.xml spreadsheetml.sheet.main", "xl/worksheets/sheet1.xml spreadsheetml.worksheet", "xl/drawings/drawing1.xml drawing")},
		{"_rels/.rels", pictureRels("rId1 officeDocument xl/workbook.xml")},
		{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` + pictureNS + `><sheets><sheet name="Berths" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", pictureRels("rId1 worksheet worksheets/sheet1.xml")},
		{"xl/worksheets/sheet1.xml", `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` + pictureNS + `><sheetData>` + rows + `</sheetData><drawing r:id="rId1"/></worksheet>`},
		{"xl/worksheets/_rels/sheet1.xml.rels", pictureRels("rId1 drawing ../drawings/drawing1.xml")},
		{"xl/drawings/drawing1.xml", `<xdr:wsDr ` + pictureNS + `>` + anchors + `</xdr:wsDr>`},
		{"xl/drawings/_rels/drawing1.xml.rels", pictureRels("rPic image ../media/pier.png", "rTwo image ../media/boat.png")},
		{"xl/media/pier.png", "pier"}, {"xl/media/boat.png", "boat"},
	})
}

func streamOf(t *testing.T, data []byte, name string, configure func(*Config)) []*model.Part {
	t.Helper()
	r := NewReader()
	if configure != nil {
		configure(r.cfg)
	}
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromReader(bytes.NewReader(data), name, model.LocaleEnglish)))
	defer r.Close()
	return testutil.CollectParts(t, r.Read(t.Context()))
}

// shownIn is a document as somebody meets it: its texts, and each picture where it
// stands.
func shownIn(parts []*model.Part) []string {
	var out []string
	for _, part := range parts {
		switch res := part.Resource.(type) {
		case *model.Block:
			out = append(out, model.RunsDisplayText(res.SourceRuns()))
		case *model.Media:
			p, ok := res.Picture()
			if !ok {
				continue
			}
			line := []string{"[" + string(p.At)}
			if p.Code != "" {
				line = append(line, "code="+p.Code)
			}
			line = append(line, "from="+strings.TrimPrefix(p.Part+p.Address, "https://example.com/"))
			if p.Text != "" {
				line = append(line, fmt.Sprintf("text=%q", p.Text))
			}
			if p.Captioned {
				line = append(line, "captioned")
			}
			if p.Row > 0 {
				line = append(line, fmt.Sprintf("cell=%d,%d", p.Row, p.Column))
			}
			if p.Slide > 0 {
				line = append(line, fmt.Sprintf("slide=%d", p.Slide))
			}
			if p.Width > 0 {
				line = append(line, fmt.Sprintf("size=%dx%d", p.Width, p.Height))
			}
			if p.Crop != (model.Crop{}) {
				line = append(line, fmt.Sprintf("crop=%v", p.Crop))
			}
			out = append(out, strings.Join(line, " ")+"]")
		}
	}
	return out
}

func wText(s string) string {
	return `<w:r><w:t xml:space="preserve">` + s + `</w:t></w:r>`
}

func wPara(runs ...string) string { return `<w:p>` + strings.Join(runs, "") + `</w:p>` }

// wGraphic is the picture part of a Word drawing.
func wGraphic(rel, inner string) string {
	return `<a:graphic><a:graphicData uri="x"><pic:pic><pic:nvPicPr><pic:cNvPr id="0" name="file.png"/><pic:cNvPicPr/></pic:nvPicPr>` +
		`<pic:blipFill><a:blip ` + rel + `/>` + inner + `</pic:blipFill><pic:spPr/></pic:pic></a:graphicData></a:graphic>`
}

func wDrawing(attrs, content string) string {
	return `<w:r><w:drawing><wp:inline><wp:extent cx="952500" cy="476250"/><wp:docPr id="1" name="Shape 1"` + attrs + `/>` + content + `</wp:inline></w:drawing></w:r>`
}

// unnamed leaves out the names of the shapes and of the sheet, which are texts of
// the file as well.
func unnamed(lines []string) []string {
	return slices.DeleteFunc(lines, func(l string) bool { return l == "file.png" || l == "Berths" || strings.HasPrefix(l, "Shape ") })
}

func TestPictures_Word(t *testing.T) {
	pier := wDrawing(` descr="The north pier"`, wGraphic(`r:embed="rPic"`, ""))
	mute := wDrawing("", wGraphic(`r:embed="rTwo"`, ""))
	alternate := func(choice, fallback string) string {
		return `<w:r><mc:AlternateContent><mc:Choice Requires="wps">` + choice + `</mc:Choice><mc:Fallback>` + fallback + `</mc:Fallback></mc:AlternateContent></w:r>`
	}
	inner := func(run string) string { return strings.TrimSuffix(strings.TrimPrefix(run, "<w:r>"), "</w:r>") }
	vml := `<w:pict><v:shape id="s" style="position:absolute;width:75pt;height:37.5pt" alt="An old picture"><v:imagedata id="rPic" r:id="rTwo" o:title=""/></v:shape></w:pict>`
	box := func(content string) string {
		return `<w:drawing><wp:inline><wp:extent cx="1905000" cy="952500"/><wp:docPr id="3" name="Shape 3"/><a:graphic><a:graphicData uri="x">` +
			`<wps:wsp><wps:spPr/><wps:txbx><w:txbxContent>` + content + `</w:txbxContent></wps:txbx></wps:wsp></a:graphicData></a:graphic></wp:inline></w:drawing>`
	}
	oldBox := func(content string) string {
		return `<w:pict><v:shape id="b" style="width:150pt;height:75pt"><v:textbox><w:txbxContent>` + content + `</w:txbxContent></v:textbox></v:shape></w:pict>`
	}
	cell := func(content string) string { return `<w:tc><w:tcPr/>` + content + `</w:tc>` }
	const placed = `[in_text code=c1 from=word/media/pier.png text="The north pier" captioned size=100x50]`
	for name, tt := range map[string]struct {
		body string
		want []string
	}{
		"in a text": {
			wPara(wText("See "), pier, wText(" first")),
			[]string{"The north pier", "See image first", placed},
		},
		"alone in its paragraph": {
			wPara(wText("Before")) + wPara(pier) + wPara(wText("After")),
			[]string{"Before", "The north pier", "image", placed, "After"},
		},
		"two in one text": {
			wPara(wText("From "), pier, wText(" to "), mute),
			[]string{"The north pier", "From image to image", placed, "[in_text code=c2 from=word/media/boat.png size=100x50]"},
		},
		"without an alternative text": {
			wPara(wText("Before")) + wPara(mute),
			[]string{"Before", "image", "[in_text code=c1 from=word/media/boat.png size=100x50]"},
		},
		"linked, in a text": {
			wPara(wText("See "), wDrawing("", wGraphic(`r:link="rWeb"`, ""))),
			[]string{"See image", "[in_text code=c1 from=pier.png size=100x50]"},
		},
		"linked, alone in its paragraph": {
			wPara(wText("Before")) + wPara(wDrawing(` descr="The north pier"`, wGraphic(`r:link="rWeb"`, ""))) + wPara(wText("After")),
			[]string{"Before", "The north pier", `[below from=pier.png text="The north pier" captioned size=100x50]`, "After"},
		},
		"linked, alone in a cell": {
			`<w:tbl><w:tr>` + cell(wPara(wText("Pier"))) + cell(wPara(wDrawing("", wGraphic(`r:link="rWeb"`, "")))) + `</w:tr></w:tbl>`,
			[]string{"Pier", "[below from=pier.png cell=1,2 size=100x50]"},
		},
		"linked, with a copy": {
			wPara(wDrawing("", wGraphic(`r:embed="rTwo" r:link="rWeb"`, ""))),
			[]string{"image", "[in_text code=c1 from=word/media/boat.png size=100x50]"},
		},
		"cropped": {
			wPara(wDrawing("", wGraphic(`r:embed="rTwo"`, `<a:srcRect l="10000" t="25000" r="-5000" b="0"/>`))),
			[]string{"image", "[in_text code=c1 from=word/media/boat.png size=100x50 crop={0.1 0.25 0 0}]"},
		},
		"hidden": {
			wPara(wText("Text"), wDrawing(` hidden="1"`, wGraphic(`r:embed="rTwo"`, ""))),
			[]string{"Textimage"},
		},
		"whose part is not in the file": {
			wPara(wText("Text"), wDrawing("", wGraphic(`r:embed="rGone"`, ""))),
			[]string{"Textimage"},
		},
		"written twice, for a program that knows less": {
			wPara(wText("Text"), alternate(inner(mute), vml)),
			[]string{"Textimage", "[in_text code=c1 from=word/media/boat.png size=100x50]"},
		},
		"in the old markup": {
			wPara(wText("Text"), `<w:r>`+vml+`</w:r>`),
			[]string{"Textimage", `[in_text code=c1 from=word/media/boat.png text="An old picture" size=100x50]`},
		},
		"in a text box with no text": {
			wPara(wText("Text"), alternate(box(wPara(mute)), oldBox(wPara(mute)))),
			[]string{"Textimage", "[in_text code=c1 from=word/media/boat.png size=100x50]"},
		},
		"in a text box, in a text": {
			wPara(wText("Text"), alternate(box(wPara(wText("Boxed"), mute)), oldBox(wPara(wText("Boxed"), mute)))),
			[]string{"Boxedimage", "[in_text code=c1 from=word/media/boat.png size=100x50]", "Textimage"},
		},
		"as the fill of a text box": {
			wPara(wText("Text"), `<w:r>`+strings.Replace(box(wPara(wText("Boxed"))), "<wps:spPr/>", `<wps:spPr><a:blipFill><a:blip r:embed="rTwo"/></a:blipFill></wps:spPr>`, 1)+`</w:r>`),
			[]string{"Boxed", "Textimage", "[in_text code=c1 from=word/media/boat.png size=200x100]"},
		},
		"in a cell": {
			`<w:tbl><w:tr>` + cell(wPara(wText("Pier"))) + cell(wPara(wText("Look"), mute)) + `</w:tr></w:tbl>`,
			[]string{"Pier", "Lookimage", "[in_text code=c1 from=word/media/boat.png size=100x50]"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, unnamed(shownIn(streamOf(t, wordPictures(t, tt.body), "a.docx", nil))))
		})
	}
}

func TestPictures_Slide(t *testing.T) {
	shape := func(tag, attrs, props, fill, xfrm, body string) string {
		return `<p:` + tag + `><p:nvPr1><p:cNvPr id="9" name="Shape 9"` + attrs + `/><p:nvPr>` + props + `</p:nvPr></p:nvPr1>` + fill +
			`<p:spPr>` + xfrm + `</p:spPr>` + body + `</p:` + tag + `>`
	}
	size := func(cx, cy int) string {
		return fmt.Sprintf(`<a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm>`, cx, cy)
	}
	pic := func(attrs, rel, props, xfrm string) string {
		return shape("pic", attrs, props, `<p:blipFill><a:blip r:embed="`+rel+`"/></p:blipFill>`, xfrm, "")
	}
	said := func(s string) string {
		return `<p:txBody><a:bodyPr/><a:p><a:r><a:t>` + s + `</a:t></a:r></a:p></p:txBody>`
	}
	text := func(s string) string { return shape("sp", "", "", "", size(9525, 9525), said(s)) }
	for name, tt := range map[string]struct {
		shapes string
		want   []string
	}{
		"with an alternative text": {
			text("Harbour") + pic(` descr="The north pier"`, "rPic", "", size(952500, 476250)) + text("Boats"),
			[]string{"Harbour", "The north pier", `[above from=ppt/media/pier.png text="The north pier" captioned size=100x50]`, "Boats"},
		},
		"without one": {
			text("Harbour") + pic("", "rPic", "", size(952500, 476250)) + text("Boats"),
			[]string{"Harbour", "[below from=ppt/media/pier.png size=100x50]", "Boats"},
		},
		"behind everything": {
			pic("", "rPic", "", size(952500, 476250)) + text("Boats") + text("Crews"),
			[]string{"Boats", "[below from=ppt/media/pier.png size=100x50]", "Crews"},
		},
		"on a slide with no text": {
			pic("", "rPic", "", size(952500, 476250)) + pic("", "rTwo", "", size(952500, 476250)),
			[]string{"[below from=ppt/media/pier.png slide=2 size=100x50]", "[below from=ppt/media/boat.png slide=2 size=100x50]"},
		},
		"in a placeholder that has the size": {
			text("Harbour") + pic("", "rTwo", `<p:ph type="pic" idx="13"/>`, ""),
			[]string{"Harbour", "[below from=ppt/media/boat.png size=200x100]"},
		},
		"in a group that shows it at half the size": {
			text("Harbour") + `<p:grpSp><p:nvGrpSpPr/><p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="952500" cy="952500"/><a:chOff x="0" y="0"/><a:chExt cx="1905000" cy="1905000"/></a:xfrm></p:grpSpPr>` +
				pic("", "rPic", "", size(1905000, 952500)) + `</p:grpSp>`,
			[]string{"Harbour", "[below from=ppt/media/pier.png size=100x50]"},
		},
		"as the fill of a shape with a text": {
			shape("sp", "", "", "", size(952500, 476250)+`<a:blipFill><a:blip r:embed="rTwo"/></a:blipFill>`, said("On the picture")),
			[]string{"On the picture", "[below from=ppt/media/boat.png size=100x50]"},
		},
		"as the fill of a shape with a text and an alternative text": {
			shape("sp", ` descr="The harbour"`, "", "", size(952500, 476250)+`<a:blipFill><a:blip r:embed="rTwo"/></a:blipFill>`, said("On the picture")),
			[]string{"The harbour", "On the picture", `[below from=ppt/media/boat.png text="The harbour" captioned size=100x50]`},
		},
		"written twice, for a program that knows less": {
			text("Harbour") + `<mc:AlternateContent><mc:Choice Requires="p14">` + pic("", "rPic", "", size(952500, 476250)) + `</mc:Choice><mc:Fallback>` + pic("", "rTwo", "", size(952500, 476250)) + `</mc:Fallback></mc:AlternateContent>`,
			[]string{"Harbour", "[below from=ppt/media/pier.png size=100x50]"},
		},
		"only for a program that knows less": {
			text("Harbour") + `<mc:AlternateContent><mc:Choice Requires="v"><p:oleObj/></mc:Choice><mc:Fallback>` + pic("", "rTwo", "", size(952500, 476250)) + `</mc:Fallback></mc:AlternateContent>`,
			[]string{"Harbour", "[below from=ppt/media/boat.png size=100x50]"},
		},
		"with a width and no height": {
			text("Harbour") + pic("", "rPic", "", size(952500, 0)),
			[]string{"Harbour", "[below from=ppt/media/pier.png]"},
		},
		"as the bullets of a text": {
			shape("sp", "", "", "", size(952500, 476250), `<p:txBody><a:bodyPr/><a:p><a:pPr><a:buBlip><a:blip r:embed="rTwo"/></a:buBlip></a:pPr><a:r><a:t>One</a:t></a:r></a:p></p:txBody>`),
			[]string{"One"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, append([]string{"Welcome"}, tt.want...), unnamed(shownIn(streamOf(t, deckPictures(t, tt.shapes), "a.pptx", nil))))
		})
	}
}

// TestPictures_SlideOfOtherMarkup: a slide can hold any number of pictures in
// markup that its parser gives no shape. None of them is a picture of the shape
// after it, and each is passed once.
func TestPictures_SlideOfOtherMarkup(t *testing.T) {
	const many = 20_000
	at := `<p:spPr><a:xfrm><a:ext cx="952500" cy="476250"/></a:xfrm></p:spPr>`
	// The numbers differ, because a package refuses a part that is one line repeated.
	each := func(shape string) string {
		var b strings.Builder
		for i := range many {
			fmt.Fprintf(&b, shape, i*7919)
		}
		return b.String()
	}
	strange := each(`<wps:wsp id="%d"><wps:spPr><a:blipFill><a:blip r:embed="rTwo"/></a:blipFill></wps:spPr></wps:wsp>`)
	plain := each(`<p:sp id="%d"><p:spPr/></p:sp>`)
	pic := `<p:pic><p:nvPicPr><p:cNvPr id="9" name="Shape 9"/></p:nvPicPr><p:blipFill><a:blip r:embed="rPic"/></p:blipFill>` + at + `</p:pic>`

	s := &slidePictures{}
	s.read([]byte(strange + pic + strange))
	require.Len(t, s.found, 2*many+1)
	first := s.found[0].end
	_, ok := s.of(first + 1)
	assert.False(t, ok, "a shape that ends elsewhere")
	assert.Len(t, s.found, 2*many, "what ended before is passed for good")
	f, ok := s.of(int64(len(strange + strings.TrimSuffix(pic, "</p:pic>"))))
	assert.True(t, ok)
	assert.Equal(t, "rPic", f.embed)
	assert.Len(t, s.found, many)

	assert.Equal(t, []string{"Welcome", "[below from=ppt/media/pier.png slide=2 size=100x50]"},
		unnamed(shownIn(streamOf(t, deckPictures(t, strange+plain+pic), "a.pptx", nil))))
}

func TestPictures_Sheet(t *testing.T) {
	cell := func(at, s string) string {
		return `<c r="` + at + `" t="inlineStr"><is><t>` + s + `</t></is></c>`
	}
	rows := `<row r="1">` + cell("A1", "Berth") + cell("B1", "Depth") + `</row><row r="3">` + cell("A3", "North") + `</row>`
	anchor := func(kind string, col, row int, ext, rel, attrs, xfrm string) string {
		return fmt.Sprintf(`<xdr:%s><xdr:from><xdr:col>%d</xdr:col><xdr:colOff>7</xdr:colOff><xdr:row>%d</xdr:row><xdr:rowOff>7</xdr:rowOff></xdr:from>%s`+
			`<xdr:pic><xdr:nvPicPr><xdr:cNvPr id="2" name="Shape 2"%s/></xdr:nvPicPr><xdr:blipFill><a:blip r:embed="%s"/></xdr:blipFill><xdr:spPr>%s</xdr:spPr></xdr:pic></xdr:%s>`,
			kind, col, row, ext, attrs, rel, xfrm, kind)
	}
	to := `<xdr:to><xdr:col>5</xdr:col><xdr:row>9</xdr:row></xdr:to>`
	one := `<xdr:ext cx="952500" cy="476250"/>`
	for name, tt := range map[string]struct {
		anchors string
		want    []string
	}{
		"between two rows, with its size": {
			anchor("oneCellAnchor", 2, 1, one, "rPic", ` descr="A map"`, ""),
			[]string{"Berth", "Depth", `[below from=xl/media/pier.png text="A map" cell=2,3 size=100x50]`, "North"},
		},
		"without a size": {
			anchor("twoCellAnchor", 2, 1, to, "rPic", "", ""),
			[]string{"Berth", "Depth", "[below from=xl/media/pier.png cell=2,3]", "North"},
		},
		"in the order of their cells": {
			anchor("oneCellAnchor", 0, 8, one, "rTwo", "", "") + anchor("oneCellAnchor", 1, 0, one, "rPic", "", ""),
			[]string{"Berth", "Depth", "[below from=xl/media/pier.png cell=1,2 size=100x50]", "North", "[below from=xl/media/boat.png cell=9,1 size=100x50]"},
		},
		"over the first cell": {
			anchor("oneCellAnchor", 0, 0, one, "rPic", "", ""),
			[]string{"Berth", "[below from=xl/media/pier.png cell=1,1 size=100x50]", "Depth", "North"},
		},
		"at no cell": {
			`<xdr:absoluteAnchor><xdr:pos x="1" y="1"/>` + one + strings.SplitN(anchor("absoluteAnchor", 0, 0, "", "rPic", "", ""), "</xdr:from>", 2)[1],
			[]string{"Berth", "Depth", "North", "[below from=xl/media/pier.png size=100x50]"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, unnamed(shownIn(streamOf(t, sheetPictureFile(t, rows, tt.anchors), "a.xlsx", nil))))
		})
	}
	t.Run("before the first text", func(t *testing.T) {
		file := sheetPictureFile(t, `<row r="5">`+cell("B5", "Berth")+cell("C5", "Depth")+`</row>`, anchor("oneCellAnchor", 0, 0, one, "rPic", "", ""))
		assert.Equal(t, []string{"Berth", "[below from=xl/media/pier.png cell=1,1 size=100x50]", "Depth"},
			unnamed(shownIn(streamOf(t, file, "a.xlsx", nil))))
	})
}

// TestPictures_LeftOut: a reader that leaves out what no translator works on says
// nothing of the pictures either, and no text of a file changes with them.
func TestPictures_LeftOut(t *testing.T) {
	file := wordPictures(t, wPara(wText("See "), wDrawing(` descr="The north pier"`, wGraphic(`r:embed="rPic"`, ""))))
	parts := streamOf(t, file, "a.docx", func(c *Config) {
		require.NoError(t, c.ApplyMap(map[string]any{"extract_non_translatable_content": false}))
	})
	for _, p := range parts {
		assert.NotEqual(t, model.PartMedia, p.Type)
	}
}

// TestPictures_Open: a picture opens by the name the stream gives it, and nothing
// that is not in the file does.
func TestPictures_Open(t *testing.T) {
	file := wordPictures(t, wPara(wDrawing("", wGraphic(`r:embed="rPic"`, ""))))
	var opener format.PictureOpener = NewReader()
	open := func(part string) (string, error) {
		r, err := opener.OpenPicture(testutil.RawDocFromReader(bytes.NewReader(file), "a.docx", model.LocaleEnglish), part)
		if err != nil {
			return "", err
		}
		defer r.Close()
		data, err := io.ReadAll(r)
		return string(data), err
	}
	got, err := open("word/media/pier.png")
	require.NoError(t, err)
	assert.Equal(t, "pier", got)
	for _, part := range []string{"", "word/media/none.png", "../word/media/pier.png", "/etc/hosts", "https://example.com/pier.png"} {
		_, err := open(part)
		assert.ErrorIs(t, err, fs.ErrNotExist, part)
	}
}
