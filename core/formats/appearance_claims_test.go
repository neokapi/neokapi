package formats_test

import (
	"fmt"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/formats/asciidoc"
	"github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/formats/openxml"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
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
	// looks is what the first block shows, after as many as before says, and spans
	// how many parts of its text look different.
	before int
	looks  model.AppearanceAnnotation
	spans  func(n int) int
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
	{
		// The name of the sheet comes before its cells.
		name: "as many cell formats, fonts and fills as cells", few: fewCells, read: officeReader, before: 1, looks: model.AppearanceAnnotation{Color: model.RGB(1, 0, 0), CellBackground: model.RGB(0, 1, 0)},
		file: func(t *testing.T, n int) string {
			var fonts, fills, formats strings.Builder
			fonts.WriteString(`<font/>`)
			for i := range n {
				fmt.Fprintf(&fonts, `<font><color rgb="FF01%04x"/></font>`, i)
				fmt.Fprintf(&fills, `<fill><patternFill patternType="solid"><fgColor rgb="FF%04x00"/></patternFill></fill>`, i+1)
				fmt.Fprintf(&formats, `<xf fontId="%d" fillId="%d"/>`, i+1, i)
			}
			return sheetFile(t, `<fonts>`+fonts.String()+`</fonts><fills>`+fills.String()+`</fills><cellXfs>`+formats.String()+`</cellXfs>`, "", 1, n,
				func(b *strings.Builder, _, n int) { fmt.Fprintf(b, `<c r="A%d" s="%d"><v>1</v></c>`, n+1, n) })
		},
	},
	{
		// The parts of the text are told apart where it stands, and not in every cell.
		name: "a text in many fonts in many cells", few: 500, read: officeReader, before: 1, looks: model.AppearanceAnnotation{CellBackground: model.RGB(255, 255, 0)}, spans: func(n int) int { return n },
		file: func(t *testing.T, n int) string {
			var text strings.Builder
			for i := range n {
				fmt.Fprintf(&text, `<r><rPr><color rgb="FF%06x"/></rPr><t>x</t></r>`, 0x100+i)
			}
			return sheetFile(t, redOnYellow+`<cellXfs><xf fontId="1" fillId="0"/></cellXfs>`, `<si>`+text.String()+`</si>`, 1, n,
				func(b *strings.Builder, _, n int) { fmt.Fprintf(b, `<c r="A%d" t="s"><v>0</v></c>`, n+1) })
		},
	},
	{
		name: "many sheets with one large style sheet", few: 50, read: officeReader, before: 1, looks: model.AppearanceAnnotation{Color: model.RGB(255, 0, 0), CellBackground: model.RGB(255, 255, 0)},
		file: func(t *testing.T, n int) string {
			return sheetFile(t, redOnYellow+`<cellXfs>`+strings.Repeat(`<xf fontId="1" fillId="0"/>`, 20_000)+`</cellXfs>`, "", n, 1,
				func(b *strings.Builder, _, _ int) { b.WriteString(`<c r="A1" s="19999"><v>1</v></c>`) })
		},
	},
	{
		// Each element has to be compared with each rule to know which hold.
		name: "many rules for many elements", few: fewCells, read: pageReader, looks: model.AppearanceAnnotation{Color: model.RGB(255, 0, 0)},
		file: func(t *testing.T, n int) string {
			var page strings.Builder
			page.WriteString("<style>" + strings.Repeat("p{color:red}", n) + "</style>")
			for i := range n {
				fmt.Fprintf(&page, `<p id="p%d">x</p>`, i)
			}
			return page.String() + words
		},
	},
	{
		name: "elements with many classes, and rules for all of them", few: 500, read: pageReader,
		file: func(t *testing.T, n int) string {
			var page strings.Builder
			page.WriteString("<style>")
			for i := range n {
				fmt.Fprintf(&page, `.c%d{color:red}`, i)
			}
			page.WriteString("</style>")
			var classes strings.Builder
			for i := range 100 {
				fmt.Fprintf(&classes, "c%d ", i+n)
			}
			for i := range n {
				fmt.Fprintf(&page, `<p id="p%d" class="%s">x</p>`, i, classes.String())
			}
			return page.String() + words
		},
	},
	{
		// Each class is looked up in each sheet, and no rule holds. What the elements
		// state themselves still does.
		name: "elements with many classes in a page of many style sheets", few: fewCells, read: pageReader, looks: model.AppearanceAnnotation{Color: model.RGB(255, 0, 0)},
		file: func(t *testing.T, n int) string {
			var page, classes strings.Builder
			for i := range 100 {
				fmt.Fprintf(&page, "<style>.s%d{color:blue}</style>", i)
				fmt.Fprintf(&classes, "c%d ", i)
			}
			for i := range n {
				fmt.Fprintf(&page, `<p id="p%d" class="%s" style="color:red">x</p>`, i, classes.String())
			}
			return page.String() + words
		},
	},
	{
		// The item ends the paragraph before it.
		name: "tags that nobody closes", few: 2000, read: pageReader, looks: model.AppearanceAnnotation{CellBackground: model.RGB(255, 0, 0)},
		file: func(t *testing.T, n int) string {
			return strings.Repeat(`<table><tr><td bgcolor="red"><p align="center"><li>`, 100) + "x" + strings.Repeat(`</table>`, 100) + strings.Repeat(`<p><li></div>x`, n) + words
		},
	},
	{
		// Each end tag looks for its start among the codes of the text.
		name: "end tags with no start in one text", few: 2000, read: pageReader, looks: model.AppearanceAnnotation{Align: model.AlignCenter},
		file: func(t *testing.T, n int) string {
			return `<h1 align="center">` + strings.Repeat(`<li style="color:red">x`, n) + strings.Repeat("</dt>x", n) + "</h1>" + words
		},
	},
	{
		// So does each end tag with a start. In a frameset the parser drops the
		// elements, so they don't count as nested.
		name: "codes in codes", few: 2000, read: pageReader,
		file: func(t *testing.T, n int) string {
			return "<frameset><p>" + strings.Repeat("<b>x", n) + strings.Repeat("</b>", n) + "</p>" + words
		},
	},
	{
		name: "a rule with a very long value, and a style in every element", few: fewCells, read: pageReader,
		file: func(t *testing.T, n int) string {
			long := strings.Repeat("x", 50*n)
			return "<style>p{color:" + long + ";background:url(" + long + ")}</style>" + strings.Repeat(`<p style="color:`+strings.Repeat("(", 50)+`">x</p>`, n) + words
		},
	},
	{
		// A cell that is empty has its colour in each of the rows it covers.
		name: "empty cells that reach down for ever", few: 500, read: pageReader, spans: func(int) int { return 0 },
		file: func(t *testing.T, n int) string {
			return "<table><tr><td>x</td>" + strings.Repeat(`<td rowspan="65534" bgcolor="red"></td><td></td>`, n) + "</tr>" + strings.Repeat("<tr><td>x</td></tr>", n) + "</table>"
		},
	},
	{
		name: "many colours on a page", few: fewCells, read: pageReader, spans: func(n int) int { return n },
		file: func(t *testing.T, n int) string {
			return "<p>" + strings.Repeat(`<b style="color:red">x</b><b style="color:lime">x</b>`, n/2) + "</p>" + words
		},
	},
	{
		// The chapters share one style sheet, which is read once, and what matching
		// its rules may cost counts for the book.
		name: "many chapters with one large style sheet", few: 100, read: bookReader, looks: model.AppearanceAnnotation{Align: model.AlignCenter},
		file: func(t *testing.T, n int) string {
			return bookFile(t, n, n, strings.Repeat("p{text-align:center}", 20*n), `<link rel="stylesheet" href="a.css"/><p>x</p>`)
		},
	},
	{
		// The sheets are as long as a sheet may be, and a book has one budget for all
		// of them. The first chapter is in the first one.
		name: "many chapters with a large style sheet each", few: 20, read: bookReader, looks: model.AppearanceAnnotation{Align: model.AlignCenter},
		file: func(t *testing.T, n int) string {
			return bookFile(t, n, n, "", "<style>"+strings.Repeat("p{text-align:center}", 15_000)+"</style><p>x</p>")
		},
	},
	{
		name: "a book that names one chapter many times", few: 100, read: bookReader,
		file: func(t *testing.T, n int) string { return bookFile(t, 1, n, "", strings.Repeat("<p>x</p>", 20*n)) },
	},
	{
		name: "a mark for each of many columns", few: fewCells, read: asciidocReader, looks: model.AppearanceAnnotation{Align: model.AlignEnd},
		file: func(_ *testing.T, n int) string {
			return `[cols="` + strings.Repeat(">,^,", n/2) + "1\"]\n|===\n" + strings.Repeat("|x\n", n) + "|===\n"
		},
	},
	{
		name: "many tables with a mark for every column there can be", few: fewCells, read: asciidocReader, looks: model.AppearanceAnnotation{Align: model.AlignCenter},
		file: func(_ *testing.T, n int) string {
			return strings.Repeat("[cols=999999999*^]\n|===\n|x\n|===\n\n", n)
		},
	},
	{
		name: "many cells that repeat over every column there can be", few: fewCells, read: asciidocReader, looks: model.AppearanceAnnotation{Align: model.AlignCenter},
		file: func(_ *testing.T, n int) string {
			return "[cols=999999999]\n|===\n" + strings.Repeat("999999999*^|x\n", n) + "|===\n"
		},
	},
}

func officeReader() format.DataFormatReader { return openxml.NewReader() }

// sheetFile is a workbook of some sheets, each with the rows of row numbers that
// row writes for it.
func sheetFile(t *testing.T, styles, texts string, sheets, rows int, row func(b *strings.Builder, sheet, n int)) string {
	const ns = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"`
	const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	parts := map[string]string{
		"xl/styles.xml":        `<styleSheet ` + ns + `>` + styles + `</styleSheet>`,
		"xl/sharedStrings.xml": `<sst ` + ns + `>` + texts + `</sst>`,
	}
	var list, rels strings.Builder
	for i := range sheets {
		var b strings.Builder
		for n := range rows {
			fmt.Fprintf(&b, `<row r="%d">`, n+1)
			row(&b, i, n)
			b.WriteString(`</row>`)
		}
		parts[fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1)] = `<worksheet ` + ns + `><sheetData>` + b.String() + `</sheetData></worksheet>`
		fmt.Fprintf(&list, `<sheet name="s%d" sheetId="%d" r:id="r%d"/>`, i+1, i+1, i+1)
		fmt.Fprintf(&rels, `<Relationship Id="r%d" Type="%s/worksheet" Target="worksheets/sheet%d.xml"/>`, i+1, rel, i+1)
	}
	parts["xl/_rels/workbook.xml.rels"] = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() +
		`<Relationship Id="s" Type="` + rel + `/styles" Target="styles.xml"/><Relationship Id="t" Type="` + rel + `/sharedStrings" Target="sharedStrings.xml"/></Relationships>`
	return officeFile(t, "xl/workbook.xml", "spreadsheetml.sheet", `<workbook `+ns+` xmlns:r="`+rel+`"><sheets>`+list.String()+`</sheets></workbook>`, parts)
}

// redOnYellow is one cell format that has a colour, on a cell that has another.
const redOnYellow = `<fonts><font/><font><color rgb="FFFF0000"/></font></fonts><fills><fill><patternFill patternType="solid"><fgColor rgb="FFFFFF00"/></patternFill></fill></fills>`

func asciidocReader() format.DataFormatReader { return asciidoc.NewReader() }

func pageReader() format.DataFormatReader { return html.NewReader() }

func bookReader() format.DataFormatReader {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	r, err := reg.NewReader("epub")
	if err != nil {
		panic(err)
	}
	return r
}

// words is so much plain text that it is what most of a page looks like.
var words = "<h1>" + strings.Repeat("words ", 10_000) + "</h1>"

// bookFile is a book of some chapters that are all the same, with a style sheet
// beside them, whose order names a chapter named times.
func bookFile(t *testing.T, chapters, named int, sheet, body string) string {
	files := map[string]string{
		"META-INF/container.xml": `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="a.opf"/></rootfiles></container>`,
		"a.css":                  sheet,
	}
	var manifest, spine strings.Builder
	for i := range chapters {
		fmt.Fprintf(&manifest, `<item id="c%d" href="c%d.xhtml"/>`, i, i)
		files[fmt.Sprintf("c%d.xhtml", i)] = `<html xmlns="http://www.w3.org/1999/xhtml"><body>` + body + `</body></html>`
	}
	for i := range named {
		fmt.Fprintf(&spine, `<itemref idref="c%d"/>`, i%chapters)
	}
	files["a.opf"] = `<package xmlns="http://www.idpf.org/2007/opf"><manifest>` + manifest.String() + `</manifest><spine>` + spine.String() + `</spine></package>`
	return zipOf(t, files)
}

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
				before := claim.before
				for _, p := range parts {
					b, ok := p.Resource.(*model.Block)
					if !ok {
						continue
					}
					if before--; before >= 0 {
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
