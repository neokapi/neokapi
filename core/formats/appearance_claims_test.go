package formats_test

import (
	"fmt"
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
		name: "a chain of styles", few: fewCells, read: wordReader,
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
		name: "a circle of styles", few: fewCells, read: wordReader, looks: model.AppearanceAnnotation{Align: model.AlignCenter},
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
		name: "a chain of table styles with parts no table has", few: fewCells / 4, read: wordReader,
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
		name: "many runs with one look", few: 12_500, read: wordReader, looks: model.AppearanceAnnotation{Color: model.RGB(255, 0, 0)},
		file: func(t *testing.T, n int) string {
			return wordFile(t, "", "<w:p>"+strings.Repeat(`<w:r><w:rPr><w:color w:val="FF0000"/></w:rPr><w:t>x</w:t></w:r>`, n)+"</w:p>")
		},
	},
	{
		// The reader joins runs that differ only in black text, so this is one run
		// with many looks.
		name: "many runs with alternating looks", few: 12_500, read: wordReader, spans: func(int) int { return 0 },
		file: func(t *testing.T, n int) string {
			return wordFile(t, "", "<w:p>"+strings.Repeat(`<w:r><w:t>x</w:t></w:r><w:r><w:rPr><w:color w:val="000000"/></w:rPr><w:t>x</w:t></w:r>`, n/2)+"</w:p>")
		},
	},
	{
		name: "many colours", few: 12_500, read: wordReader, spans: func(n int) int { return n },
		file: func(t *testing.T, n int) string {
			return wordFile(t, "", "<w:p>"+strings.Repeat(`<w:r><w:rPr><w:color w:val="FF0000"/></w:rPr><w:t>x</w:t></w:r><w:r><w:rPr><w:color w:val="00FF00"/></w:rPr><w:t>x</w:t></w:r>`, n/2)+"</w:p>")
		},
	},
	{
		name: "many languages", few: 12_500, read: wordReader,
		file: func(t *testing.T, n int) string {
			return wordFile(t, "", "<w:p>"+strings.Repeat(`<w:r><w:rPr><w:lang w:val="fr-FR"/></w:rPr><w:t>x</w:t></w:r><w:r><w:rPr><w:lang w:val="de-DE"/></w:rPr><w:t>x</w:t></w:r>`, n/2)+"</w:p>")
		},
	},
}

func wordReader() format.DataFormatReader { return openxml.NewReader() }

func wordFile(t *testing.T, styles, body string) string {
	const ns = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`
	return officeFile(t, "word/document.xml", "wordprocessingml.document.main", `<w:document `+ns+`><w:body>`+body+`</w:body></w:document>`, map[string]string{
		"word/_rels/document.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`,
		"word/styles.xml":              `<w:styles ` + ns + `>` + styles + `</w:styles>`,
	})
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
