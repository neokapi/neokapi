package formats_test

import (
	"fmt"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/openxml"
	"github.com/neokapi/neokapi/core/model"
)

// A document can claim any chain of styles, any part of a table and any number
// of looks in one paragraph. These documents claim far more than a real one has.
// As in table_claims_test.go what is measured is how the work grows, counted in
// what is allocated.
var claimedLooks = []struct {
	name string
	few  int
	file func(t *testing.T, n int) string
	read func() format.DataFormatReader
	// looks is what the first block shows, and spans how many parts of its text
	// look different.
	looks model.AppearanceAnnotation
	spans func(n int) int
}{
	{
		name: "a chain of styles", few: fewCells, read: officeReader,
		file: func(t *testing.T, n int) string {
			var styles, body strings.Builder
			for i := range n {
				fmt.Fprintf(&styles, `<w:style w:type="paragraph" w:styleId="s%d"><w:basedOn w:val="s%d"/><w:rPr><w:color w:val="%06x"/></w:rPr></w:style>`, i, i+1, i)
				fmt.Fprintf(&body, `<w:p><w:pPr><w:pStyle w:val="s%d"/></w:pPr><w:r><w:t>x</w:t></w:r></w:p>`, i)
			}
			// The one style that sets an alignment is further away than a look is
			// taken from.
			fmt.Fprintf(&styles, `<w:style w:type="paragraph" w:styleId="s%d"><w:pPr><w:jc w:val="center"/></w:pPr></w:style>`, n)
			return wordFile(t, styles.String(), body.String())
		},
	},
	{
		name: "a circle of styles", few: fewCells, read: officeReader, looks: model.AppearanceAnnotation{Align: model.AlignCenter},
		file: func(t *testing.T, n int) string {
			var body strings.Builder
			for range n {
				body.WriteString(`<w:p><w:pPr><w:pStyle w:val="a"/></w:pPr><w:r><w:t>x</w:t></w:r></w:p>`)
			}
			return wordFile(t, `<w:style w:type="paragraph" w:styleId="a"><w:basedOn w:val="b"/></w:style>`+
				`<w:style w:type="paragraph" w:styleId="b"><w:basedOn w:val="a"/><w:pPr><w:jc w:val="center"/></w:pPr></w:style>`, body.String())
		},
	},
	{
		name: "a chain of table styles with parts no table has", few: fewCells / 4, read: officeReader,
		file: func(t *testing.T, n int) string {
			var styles, body strings.Builder
			for i := range n {
				fmt.Fprintf(&styles, `<w:style w:type="table" w:styleId="s%d"><w:basedOn w:val="s%d"/>`, i, i+1)
				for part := range 10 {
					fmt.Fprintf(&styles, `<w:tblStylePr w:type="part%d-%d"><w:rPr><w:color w:val="FF0000"/></w:rPr></w:tblStylePr>`, i, part)
				}
				styles.WriteString(`</w:style>`)
				fmt.Fprintf(&body, `<w:tbl><w:tblPr><w:tblStyle w:val="s%d"/></w:tblPr><w:tr><w:tc><w:p><w:r><w:t>x</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`, i)
			}
			return wordFile(t, styles.String(), body.String())
		},
	},
	{
		name: "many runs with one look", few: 12_500, read: officeReader, looks: model.AppearanceAnnotation{Color: model.RGB(255, 0, 0)},
		file: func(t *testing.T, n int) string {
			return wordFile(t, "", "<w:p>"+strings.Repeat(`<w:r><w:rPr><w:color w:val="FF0000"/></w:rPr><w:t>x</w:t></w:r>`, n)+"</w:p>")
		},
	},
	{
		// The reader joins runs that differ only in black text, so this is one run
		// with many looks.
		name: "many runs with alternating looks", few: 12_500, read: officeReader, spans: func(int) int { return 0 },
		file: func(t *testing.T, n int) string {
			return wordFile(t, "", "<w:p>"+strings.Repeat(`<w:r><w:t>x</w:t></w:r><w:r><w:rPr><w:color w:val="000000"/></w:rPr><w:t>x</w:t></w:r>`, n/2)+"</w:p>")
		},
	},
	{
		name: "many colours", few: 12_500, read: officeReader, spans: func(n int) int { return n },
		file: func(t *testing.T, n int) string {
			return wordFile(t, "", "<w:p>"+strings.Repeat(`<w:r><w:rPr><w:color w:val="FF0000"/></w:rPr><w:t>x</w:t></w:r><w:r><w:rPr><w:color w:val="00FF00"/></w:rPr><w:t>x</w:t></w:r>`, n/2)+"</w:p>")
		},
	},
	{
		name: "many languages", few: 12_500, read: officeReader,
		file: func(t *testing.T, n int) string {
			return wordFile(t, "", "<w:p>"+strings.Repeat(`<w:r><w:rPr><w:lang w:val="fr-FR"/></w:rPr><w:t>x</w:t></w:r><w:r><w:rPr><w:lang w:val="de-DE"/></w:rPr><w:t>x</w:t></w:r>`, n/2)+"</w:p>")
		},
	},
	{
		// Each of these is read ahead of the parser.
		name: "properties of shapes inside one another", few: 10_000, read: officeReader, spans: func(int) int { return 0 },
		file: func(t *testing.T, n int) string {
			nest := `<p:sp>` + strings.Repeat(`<p:spPr>`, 200) + strings.Repeat(`</p:spPr>`, 200) + `<p:txBody><a:p><a:r><a:t>x</a:t></a:r></a:p></p:txBody></p:sp>`
			return slideFile(t, strings.Repeat(nest, n/200))
		},
	},
	{
		name: "tables inside one another that treat their last row differently", few: 5_000, read: officeReader, spans: func(int) int { return 0 },
		file: func(t *testing.T, n int) string {
			nest := strings.Repeat(`<a:tbl><a:tblPr lastRow="1"/><a:tr><a:tc>`, 100) + `<a:txBody><a:p><a:r><a:t>x</a:t></a:r></a:p></a:txBody>` + strings.Repeat(`<a:tcPr/></a:tc></a:tr></a:tbl>`, 100)
			return slideFile(t, strings.Repeat(nest, n/100))
		},
	},
	{
		name: "a cell of many paragraphs", few: fewCells, read: officeReader, looks: model.AppearanceAnnotation{},
		file: func(t *testing.T, n int) string {
			return slideFile(t, `<a:tbl><a:tblPr/><a:tr><a:tc><a:txBody>`+strings.Repeat(`<a:p><a:r><a:t>x</a:t></a:r></a:p>`, n)+`</a:txBody><a:tcPr><a:solidFill><a:srgbClr val="FF0000"/></a:solidFill></a:tcPr></a:tc></a:tr></a:tbl>`)
		},
	},
	{
		name: "many colours on a slide", few: 12_500, read: officeReader, spans: func(n int) int { return n },
		file: func(t *testing.T, n int) string {
			red, green := `<a:r><a:rPr><a:solidFill><a:srgbClr val="FF0000"/></a:solidFill></a:rPr><a:t>x</a:t></a:r>`, `<a:r><a:rPr><a:solidFill><a:srgbClr val="00FF00"/></a:solidFill></a:rPr><a:t>x</a:t></a:r>`
			return slideFile(t, `<p:sp><p:txBody><a:p>`+strings.Repeat(red+green, n/2)+`</a:p></p:txBody></p:sp>`)
		},
	},
	{
		// Each slide has a layout and a master of its own, and they all name one
		// theme.
		name: "many masters with one large theme", few: 200, read: officeReader, looks: model.AppearanceAnnotation{Color: model.Color{Value: "#ff0000", Theme: model.ThemeAccent1}},
		file: func(t *testing.T, n int) string {
			files := map[string]string{
				"ppt/theme/theme1.xml": `<a:theme ` + deckNamespaces + `><a:clrScheme><a:accent1><a:srgbClr val="FF0000"/></a:accent1></a:clrScheme>` +
					`<a:fillStyleLst>` + strings.Repeat(`<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`, 20*n) + `</a:fillStyleLst></a:theme>`,
			}
			var slides []string
			for i := range n {
				slide, layout, master := fmt.Sprintf("slides/slide%d.xml", i+1), fmt.Sprintf("slideLayouts/slideLayout%d.xml", i+1), fmt.Sprintf("slideMasters/slideMaster%d.xml", i+1)
				slides = append(slides, "slide", slide)
				addPart(files, slide, `<p:sld `+deckNamespaces+`><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:rPr><a:solidFill><a:schemeClr val="accent1"/></a:solidFill></a:rPr><a:t>x</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`, "slideLayout", "../"+layout)
				addPart(files, layout, `<p:sldLayout `+deckNamespaces+`/>`, "slideMaster", "../"+master)
				addPart(files, master, `<p:sldMaster `+deckNamespaces+`/>`, "theme", "../theme/theme1.xml")
			}
			return deckFile(t, files, slides...)
		},
	},
	{
		name: "a colour changed many times", few: 12_500, read: officeReader,
		file: func(t *testing.T, n int) string {
			return slideFile(t, `<p:sp><p:txBody><a:p><a:r><a:rPr><a:solidFill><a:srgbClr val="FF0000">`+strings.Repeat(`<a:lumMod val="90000"/>`, n)+`</a:srgbClr></a:solidFill></a:rPr><a:t>x</a:t></a:r></a:p></p:txBody></p:sp>`)
		},
	},
}

func officeReader() format.DataFormatReader { return openxml.NewReader() }

func wordFile(t *testing.T, styles, body string) string {
	const ns = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`
	return officeFile(t, "word/document.xml", "wordprocessingml.document.main", `<w:document `+ns+`><w:body>`+body+`</w:body></w:document>`, map[string]string{
		"word/_rels/document.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`,
		"word/styles.xml":              `<w:styles ` + ns + `>` + styles + `</w:styles>`,
	})
}

const deckNamespaces = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`

// addPart adds a part of a presentation, and what it is related to: kinds and
// targets by turns.
func addPart(files map[string]string, part, content string, related ...string) {
	if content != "" {
		files["ppt/"+part] = content
	}
	folder, name := path.Split(part)
	var rels strings.Builder
	for i := 0; i+1 < len(related); i += 2 {
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/%s" Target="%s"/>`, i+1, related[i], related[i+1])
	}
	files["ppt/"+folder+"_rels/"+name+".rels"] = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() + `</Relationships>`
}

func deckFile(t *testing.T, files map[string]string, related ...string) string {
	addPart(files, "presentation.xml", "", related...)
	return officeFile(t, "ppt/presentation.xml", "presentationml.presentation", `<p:presentation `+deckNamespaces+`/>`, files)
}

// slideFile is a presentation of one slide.
func slideFile(t *testing.T, shapes string) string {
	files := map[string]string{}
	addPart(files, "slides/slide1.xml", `<p:sld `+deckNamespaces+`><p:cSld><p:spTree>`+shapes+`</p:spTree></p:cSld></p:sld>`, "slideLayout", "../slideLayouts/slideLayout1.xml")
	addPart(files, "slideLayouts/slideLayout1.xml", `<p:sldLayout `+deckNamespaces+`/>`, "slideMaster", "../slideMasters/slideMaster1.xml")
	addPart(files, "slideMasters/slideMaster1.xml", `<p:sldMaster `+deckNamespaces+`/>`)
	return deckFile(t, files, "slide", "slides/slide1.xml")
}

func TestAppearanceClaims_ReadersFollowTheFile(t *testing.T) {
	for _, claim := range claimedLooks {
		t.Run(claim.name, func(t *testing.T) {
			cost := func(n int) uint64 {
				file := claim.file(t, n)
				var parts []*model.Part
				spent := work(func() { parts = readTableFile(t, claim.read(), true, file) })
				for _, p := range parts {
					b, ok := p.Resource.(*model.Block)
					if !ok {
						continue
					}
					assert.Equal(t, claim.looks, b.Appearance())
					if claim.spans != nil {
						spans := 0
						if o := b.OverlayOf(model.OverlayAppearance); o != nil {
							spans = len(o.Spans)
						}
						assert.Equal(t, claim.spans(n), spans)
					}
					break
				}
				return spent
			}
			few, many := cost(claim.few), cost(4*claim.few)
			assert.LessOrEqual(t, many, 6*few+8<<20, "%d cost %d bytes, and %d cost %d", claim.few, few, 4*claim.few, many)
		})
	}
}
