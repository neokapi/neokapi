package openxml

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// A content control may stand around paragraphs, whole tables, rows and cells,
// and other wrappers may stand in it. Each of its tags is structure of the
// document, so a write gives all of them back.

const controlPr = `<w:sdtPr><w:id w:val="7"/><w:docPartObj><w:docPartGallery w:val="Cover Pages"/><w:docPartUnique/></w:docPartObj></w:sdtPr>`

func inControl(content string) string {
	return `<w:sdt>` + controlPr + `<w:sdtEndPr/><w:sdtContent>` + content + `</w:sdtContent></w:sdt>`
}

func plainPara(text string) string {
	return `<w:p w:rsidR="00A1"><w:r><w:t xml:space="preserve">` + text + `</w:t></w:r></w:p>`
}

func plainCell(text string) string {
	return `<w:tc><w:tcPr><w:tcW w:w="100" w:type="dxa"/></w:tcPr>` + plainPara(text) + `</w:tc>`
}

func plainTable(rows string) string {
	return `<w:tbl><w:tblPr><w:tblW w:w="0" w:type="auto"/></w:tblPr><w:tblGrid><w:gridCol w:w="100"/><w:gridCol w:w="100"/></w:tblGrid>` + rows + `</w:tbl>`
}

const trPr = `<w:trPr><w:cantSplit/></w:trPr>`

// controlBodies holds one body for each place a control or a wrapper can take
// around blocks. Every body has the texts "One" and "Two".
var controlBodies = []struct{ name, body string }{
	{"around a paragraph", inControl(plainPara("One")) + plainPara("Two")},
	{"around a table", inControl(plainTable(`<w:tr>` + trPr + plainCell("One") + plainCell("Two") + `</w:tr>`))},
	{"around a table and a paragraph", inControl(plainTable(`<w:tr>`+plainCell("One")+`</w:tr>`) + plainPara("Two"))},
	{"around a table in a table", inControl(plainTable(`<w:tr><w:tc>` + plainTable(`<w:tr>`+plainCell("One")+`</w:tr>`) + plainPara("Two") + `</w:tc></w:tr>`))},
	{"around a row", plainTable(inControl(`<w:tr>`+trPr+plainCell("One")+`</w:tr>`) + `<w:tr>` + plainCell("Two") + `</w:tr>`)},
	{"around a cell after the row properties", plainTable(`<w:tr>` + trPr + inControl(plainCell("One")) + plainCell("Two") + `</w:tr>`)},
	{"around the first cell of a row without properties", plainTable(`<w:tr>` + inControl(plainCell("One")) + plainCell("Two") + `</w:tr>`)},
	{"around the last cell", plainTable(`<w:tr>` + plainCell("One") + inControl(plainCell("Two")) + `</w:tr>`)},
	{"around the paragraph of a cell", plainTable(`<w:tr><w:tc><w:tcPr/>` + inControl(plainPara("One")) + `</w:tc>` + plainCell("Two") + `</w:tr>`)},
	{"in a control", inControl(inControl(plainTable(`<w:tr>`+plainCell("One")+`</w:tr>`)) + plainPara("Two"))},
	{"around cells in a control around the table", inControl(plainTable(`<w:tr>` + inControl(plainCell("One")) + inControl(plainCell("Two")) + `</w:tr>`))},
	{"with bookmarks and permissions between blocks", inControl(`<w:bookmarkStart w:id="3" w:name="here"/>` + plainPara("One") + `<w:bookmarkEnd w:id="3"/><w:permStart w:id="4" w:edGrp="everyone"/>` + plainPara("Two") + `<w:permEnd w:id="4"/>`)},
	{"written with indentation", inControl("\r\n    " + plainPara("One") + "\r\n    " + plainPara("Two") + "\r\n  ")},
	{"around custom XML", inControl(`<w:customXml w:uri="urn:a" w:element="part"><w:customXmlPr><w:attr w:name="k" w:val="v"/></w:customXmlPr>` + plainTable(`<w:tr>`+plainCell("One")+`</w:tr>`) + plainPara("Two") + `</w:customXml>`)},
	{"in custom XML", `<w:customXml w:uri="urn:a" w:element="part">` + inControl(plainTable(`<w:tr>`+plainCell("One")+`</w:tr>`)) + `</w:customXml>` + plainPara("Two")},
	{"around a smart tag", inControl(`<w:smartTag w:uri="urn:a" w:element="place"><w:smartTagPr><w:attr w:name="k" w:val="v"/></w:smartTagPr>` + plainPara("One") + `</w:smartTag>` + plainPara("Two"))},
	{"without content", `<w:sdt>` + controlPr + `<w:sdtContent/></w:sdt>` + plainPara("One") + `<w:sdt>` + controlPr + `</w:sdt>` + plainPara("Two")},
}

// controlParts are the parts of a document that hold blocks.
var controlParts = []struct{ part, root, relType, before, after string }{
	{"word/document.xml", "document", "", `<w:body>`, `<w:sectPr/></w:body>`},
	{"word/header1.xml", "hdr", relTypeHeader, "", ""},
	{"word/footer1.xml", "ftr", relTypeFooter, "", ""},
	{"word/footnotes.xml", "footnotes", relTypeFootnotes, `<w:footnote w:id="2">`, `</w:footnote>`},
	{"word/endnotes.xml", "endnotes", relTypeEndnotes, `<w:endnote w:id="2">`, `</w:endnote>`},
}

func TestContentControl_WriteKeepsEveryTag(t *testing.T) {
	for _, p := range controlParts {
		for _, tc := range controlBodies {
			t.Run(p.root+"/"+tc.name, func(t *testing.T) {
				content := `<w:` + p.root + ` ` + wmlNS + `>` + p.before + tc.body + p.after + `</w:` + p.root + `>`
				parts := map[string]string{p.part: content}
				if p.relType != "" {
					parts["word/document.xml"] = `<w:document ` + wmlNS + `><w:body>` + plainPara("Beside") + `</w:body></w:document>`
					parts["word/_rels/document.xml.rels"] = relsOf(p.relType, strings.TrimPrefix(p.part, "word/"))
				}
				pkg := docxWithParts(t, parts)

				edited := editSourceInPlace(t, pkg, "a.docx", func(b *model.Block) { editFirst(b, "One", "First") })
				assert.Equal(t, strings.Replace(content, "One", "First", 1), string(zipPart(t, edited, p.part)),
					"an edit of one text changes nothing else")

				translated := skeletonWriteBack(t, pkg, "nb", func(b *model.Block) string { return b.SourceText() + " nb" })
				assert.Equal(t, strings.NewReplacer("One", "One nb", "Two", "Two nb").Replace(content), string(zipPart(t, translated, p.part)),
					"a translation changes the texts and nothing else")
			})
		}
	}
}

// The control of a text box goes back as it came when a text beside it changes.
func TestContentControl_InATextBoxKeepsEveryTag(t *testing.T) {
	box := func(content string) string {
		return `<w:p><w:r><w:pict><v:shape xmlns:v="urn:schemas-microsoft-com:vml"><v:textbox><w:txbxContent>` + content + `</w:txbxContent></v:textbox></v:shape></w:pict></w:r></w:p>`
	}
	for _, tc := range controlBodies {
		t.Run(tc.name, func(t *testing.T) {
			body := box(tc.body+plainPara("Beside")) + plainPara("After")
			got := editedBody(t, body, "Beside", "Next to it")
			for _, tag := range []string{"sdt", "sdtContent", "tbl", "tr", "tc", "customXml", "smartTag"} {
				assert.Equalf(t, strings.Count(body, "</w:"+tag+">"), strings.Count(got, "</w:"+tag+">"), "%s elements", tag)
			}
			assert.Contains(t, got, "Next to it")
		})
	}
}

// A table in a content control gives its blocks no table, row or cell in their
// names, and they are cells of the table all the same. A cell that a control
// wraps at the start of a row without properties is read as a cell of that row.
func TestContentControl_NamesOfTheBlocks(t *testing.T) {
	read := func(body string) (names, places []string) {
		for _, b := range readBlocksWith(t, replayDocx(t, body), "a.docx", nil) {
			if b.Translatable && b.Type != "property" {
				names = append(names, b.Name)
				if s, ok := b.Structure(); ok && s != nil && s.Cell != nil {
					places = append(places, fmt.Sprintf("%s %d,%d of %d", s.Role, s.Cell.Row, s.Cell.Column, s.Cell.Columns))
				}
			}
		}
		return names, places
	}
	names := func(body string) []string {
		n, _ := read(body)
		return n
	}
	row := func(cells string) string { return plainTable(`<w:tr>` + cells + `</w:tr>`) }

	paras := names(plainPara("One") + plainPara("Two"))
	require.Len(t, paras, 2)
	cells := names(row(plainCell("One") + plainCell("Two")))
	require.Len(t, cells, 2)
	require.NotEqual(t, paras, cells)

	assert.Equal(t, paras, names(inControl(row(plainCell("One")+plainCell("Two")))), "a table in a control")
	assert.Equal(t, paras, names(inControl(row(inControl(plainCell("One"))+plainCell("Two")))), "a control in that table")
	assert.Equal(t, cells, names(row(inControl(plainCell("One"))+plainCell("Two"))), "a control at the start of a row")

	for what, body := range map[string]string{
		"no control":                row(plainCell("One") + plainCell("Two")),
		"a table in a control":      inControl(row(plainCell("One") + plainCell("Two"))),
		"a row in a control":        plainTable(inControl(`<w:tr>` + plainCell("One") + plainCell("Two") + `</w:tr>`)),
		"the cells in a control":    row(inControl(plainCell("One") + plainCell("Two"))),
		"one cell in a control":     row(inControl(plainCell("One")) + plainCell("Two")),
		"another cell in a control": row(plainCell("One") + inControl(plainCell("Two"))),
	} {
		_, places := read(body)
		assert.Equal(t, []string{"table-cell 1,1 of 2", "table-cell 1,2 of 2"}, places, what)
	}
}
