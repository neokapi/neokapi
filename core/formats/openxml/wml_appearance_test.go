package openxml

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

const officeTheme = `<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:themeElements><a:clrScheme name="Office">
<a:dk1><a:sysClr val="windowText" lastClr="000000"/></a:dk1><a:lt1><a:sysClr val="window" lastClr="FFFFFF"/></a:lt1>
<a:dk2><a:srgbClr val="44546A"/></a:dk2><a:lt2><a:srgbClr val="E7E6E6"/></a:lt2>
<a:accent1><a:srgbClr val="4472C4"/></a:accent1><a:accent2><a:srgbClr val="ED7D31"/></a:accent2>
<a:hlink><a:srgbClr val="0563C1"/></a:hlink><a:folHlink><a:srgbClr val="954F72"/></a:folHlink>
</a:clrScheme><a:fmtScheme name="x"><a:fillStyleLst><a:accent1><a:srgbClr val="FF0000"/></a:accent1></a:fillStyleLst></a:fmtScheme></a:themeElements></a:theme>`

const plainStyles = `<w:docDefaults><w:rPrDefault><w:rPr><w:sz w:val="20"/></w:rPr></w:rPrDefault></w:docDefaults>
<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:rPr><w:sz w:val="22"/></w:rPr></w:style>`

// docxLooking is a Word document with the given body and styles and the Office
// theme.
func docxLooking(t *testing.T, body, styles string) []byte {
	t.Helper()
	return zipBytes(t, [][2]string{
		{"[Content_Types].xml", validContentTypes},
		{"_rels/.rels", validRootRels},
		{"word/_rels/document.xml.rels", relsOf(relTypeStyles, "styles.xml", relTypeTheme, "theme/theme1.xml")},
		{"word/document.xml", `<w:document ` + nsWML + `><w:body>` + body + `</w:body></w:document>`},
		{"word/styles.xml", `<w:styles ` + nsWML + `>` + styles + `</w:styles>`},
		{"word/theme/theme1.xml", officeTheme},
	})
}

func lookOf(a model.AppearanceAnnotation) string {
	var out []string
	add := func(name, value string) {
		if value != "" {
			out = append(out, name+value)
		}
	}
	color := func(c model.Color) string {
		if c.Theme != "" {
			return c.Value + "(" + string(c.Theme) + ")"
		}
		return c.Value
	}
	add("", string(a.Align))
	add("", color(a.Color))
	add("on ", color(a.Background))
	add("", string(a.Size))
	add("cell ", color(a.CellBackground))
	return strings.Join(out, " ")
}

// looksOf writes out how each block of a document looks: its text, the whole of
// it, and the parts of it that differ.
func looksOf(t *testing.T, data []byte) []string {
	t.Helper()
	var out []string
	for _, b := range readBlocksWith(t, data, "x.docx", nil) {
		var line strings.Builder
		line.WriteString(b.SourceText())
		if whole := lookOf(b.Appearance()); whole != "" {
			line.WriteString(" {" + whole + "}")
		}
		for _, o := range b.Overlays {
			if o.Type != model.OverlayAppearance {
				continue
			}
			for _, s := range o.Spans {
				fmt.Fprintf(&line, " [%s: %s]", model.RunsText(s.Range.ExtractRuns(b.SourceRuns())), lookOf(*s.Value.(*model.AppearanceAnnotation)))
			}
		}
		if at, ok := b.Structure(); ok && at != nil && at.Cell != nil {
			for _, f := range at.Cell.Blanks {
				fmt.Fprintf(&line, " blank %d,%d+%d %s", f.Row, f.Column, max(f.Columns, 1), f.Background.Value)
			}
		}
		out = append(out, line.String())
	}
	return out
}

func wr(props, text string) string {
	if props != "" {
		props = "<w:rPr>" + props + "</w:rPr>"
	}
	return "<w:r>" + props + `<w:t xml:space="preserve">` + text + "</w:t></w:r>"
}

func wp(props string, runs ...string) string {
	if props != "" {
		props = "<w:pPr>" + props + "</w:pPr>"
	}
	return "<w:p>" + props + strings.Join(runs, "") + "</w:p>"
}

func TestWMLAppearance_Runs(t *testing.T) {
	const red, black = `<w:color w:val="FF0000"/>`, `<w:color w:val="000000"/>`
	tests := map[string]struct{ body, want string }{
		"nothing stated":                  {wp("", wr("", "Plain text")), "Plain text"},
		"one word":                        {wp("", wr("", "Pay "), wr(red, "now"), wr("", " please")), "Pay now please [now: #ff0000]"},
		"all of it":                       {wp("", wr(red, "Pay "), wr(red+"<w:b/>", "now")), "Pay now {#ff0000}"},
		"the default colour":              {wp("", wr(black, "Pay "), wr(`<w:color w:val="auto"/>`, "now")), "Pay now"},
		"black joined with its neighbour": {wp("", wr("", "Pay "), wr(black, "now"), wr("", " all")), "Pay now all"},
		"a theme colour":                  {wp("", wr(`<w:color w:val="123456" w:themeColor="accent1"/>`, "Pay")), "Pay {#4472c4(accent1)}"},
		"a tint and a shade": {wp("",
			wr(`<w:color w:val="000000" w:themeColor="accent1" w:themeTint="99"/>`, "light"),
			wr(`<w:color w:val="000000" w:themeColor="accent1" w:themeShade="BF"/>`, "dark")),
			"lightdark [light: #8faadc(accent1)] [dark: #2f5496(accent1)]"},
		"a theme colour nobody knows": {wp("", wr(`<w:color w:val="112233" w:themeColor="accent9"/>`, "Pay")), "Pay {#112233}"},
		"a value that is no colour":   {wp("", wr(`<w:color w:val="red;background:url(//x)"/>`, "Pay"), wr(`<w:color w:val="`+strings.Repeat("F", 5000)+`"/>`, "ment")), "Payment"},
		"a highlight":                 {wp("", wr("", "Pay "), wr(`<w:highlight w:val="yellow"/>`, "now")), "Pay now [now: on #ffff00]"},
		"a highlight over a shading":  {wp("", wr(`<w:highlight w:val="yellow"/><w:shd w:val="clear" w:color="auto" w:fill="112233"/>`, "Pay")), "Pay {on #ffff00}"},
		"no highlight over a shading": {wp("", wr(`<w:highlight w:val="none"/><w:shd w:val="clear" w:color="auto" w:fill="112233"/>`, "Pay")), "Pay {on #112233}"},
		"a pattern of two colours":    {wp("", wr(`<w:shd w:val="pct50" w:color="000000" w:fill="FFFFFF"/>`, "Pay")), "Pay {on #808080}"},
		"white text on a pattern":     {wp("", wr(`<w:color w:val="FFFFFF"/><w:shd w:val="diagStripe" w:color="000000" w:fill="333333"/>`, "Pay")), "Pay"},
		"sizes": {wp("",
			wr(`<w:sz w:val="14"/>`, "a"), wr(`<w:sz w:val="18"/>`, "b"), wr(`<w:sz w:val="22"/>`, "c"),
			wr(`<w:sz w:val="28"/>`, "d"), wr(`<w:sz w:val="36"/>`, "e"), wr(`<w:sz w:val="60"/>`, "f"), wr(`<w:sz w:val="x"/>`, "g")),
			"abcdefg [a: x-small] [b: small] [d: large] [e: x-large] [f: xx-large]"},
		"hidden text and a tracked deletion": {wp("", wr("", "Pay "), wr(red+"<w:vanish/>", "secret"),
			`<w:del w:id="1" w:author="a"><w:r><w:rPr>`+red+`</w:rPr><w:delText>old</w:delText></w:r></w:del>`, wr(red, "now")),
			"Pay now [now: #ff0000]"},
		"a field's code": {wp("", wr("", "Page "),
			`<w:r><w:rPr>`+red+`</w:rPr><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:rPr>`+red+`</w:rPr><w:instrText>PAGE</w:instrText></w:r>`+
				`<w:r><w:fldChar w:fldCharType="separate"/></w:r>`+wr(red, "3")+`<w:r><w:fldChar w:fldCharType="end"/></w:r>`, wr("", " of it")),
			"Page  of it"},
		"what a tracked change says of before": {wp("", wr(`<w:rPrChange w:id="1" w:author="a"><w:rPr>`+red+`</w:rPr></w:rPrChange>`, "Pay")), "Pay"},
		"a space between two red words":        {wp("", wr(red, "Pay"), wr("", " "), wr(red, "now")), "Pay now {#ff0000}"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, []string{tc.want}, looksOf(t, docxLooking(t, tc.body, plainStyles)))
		})
	}
}

func TestWMLAppearance_Paragraphs(t *testing.T) {
	styles := plainStyles + `
<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/><w:pPr><w:jc w:val="center"/></w:pPr><w:rPr><w:color w:val="2F5496" w:themeColor="accent1" w:themeShade="BF"/><w:sz w:val="32"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Note"><w:name w:val="Note"/><w:basedOn w:val="Base"/><w:pPr><w:shd w:val="clear" w:color="auto" w:fill="FFF2CC"/><w:rPr><w:color w:val="00FF00"/></w:rPr></w:pPr></w:style>
<w:style w:type="paragraph" w:styleId="Base"><w:name w:val="Base"/><w:basedOn w:val="Note"/><w:rPr><w:sz w:val="18"/></w:rPr></w:style>
<w:style w:type="character" w:styleId="Emphasis"><w:name w:val="Emphasis"/><w:rPr><w:color w:val="C00000"/></w:rPr></w:style>
<w:style w:type="character" w:styleId="Hyperlink"><w:name w:val="Hyperlink"/><w:rPr><w:color w:val="0563C1" w:themeColor="hyperlink"/></w:rPr></w:style>`
	const field = `<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText>HYPERLINK "https://example.com"</w:instrText></w:r><w:r><w:fldChar w:fldCharType="separate"/></w:r>`
	tests := map[string]struct{ body, want string }{
		"start":                      {wp(`<w:jc w:val="left"/>`, wr("", "Text")), "Text"},
		"end":                        {wp(`<w:jc w:val="right"/>`, wr("", "Text")), "Text {end}"},
		"end of a line from right":   {wp(`<w:bidi/><w:jc w:val="right"/>`, wr("", "Text")), "Text {end}"},
		"justify":                    {wp(`<w:jc w:val="both"/>`, wr("", "Text")), "Text {justify}"},
		"alignment nobody knows":     {wp(`<w:jc w:val="x&quot;y"/>`, wr("", "Text")), "Text"},
		"a heading is not large":     {wp(`<w:pStyle w:val="Heading1"/>`, wr("", "Title")), "Title {center #2f5496(accent1)}"},
		"part of a heading is":       {wp(`<w:pStyle w:val="Heading1"/><w:jc w:val="left"/>`, wr("", "Title "), wr(`<w:color w:val="auto"/><w:sz w:val="20"/>`, "small")), "Title small [Title : #2f5496(accent1)] [small: x-small]"},
		"styles based on each other": {wp(`<w:pStyle w:val="Note"/>`, wr("", "Text")), "Text {on #fff2cc small}"},
		"the paragraph mark's own":   {wp(`<w:rPr><w:color w:val="FF0000"/><w:shd w:val="clear" w:fill="FF0000"/></w:rPr>`, wr("", "Text")), "Text"},
		"what was before a change":   {wp(`<w:pPrChange w:id="1" w:author="a"><w:pPr><w:jc w:val="right"/></w:pPr></w:pPrChange>`, wr("", "Text")), "Text"},
		"a character style":          {wp("", wr("", "A "), wr(`<w:rStyle w:val="Emphasis"/>`, "word")), "A word [word: #c00000]"},
		"a link's own colour": {wp("", wr("", "See "), field, wr(`<w:rStyle w:val="Hyperlink"/>`, "this"), `<w:r><w:fldChar w:fldCharType="end"/></w:r>`,
			`<w:hyperlink w:anchor="x">`+wr(`<w:color w:val="0563C1" w:themeColor="hyperlink"/>`, "that")+wr(`<w:color w:val="FF0000"/>`, "red")+`</w:hyperlink>`), "See thisthatred [red: #ff0000]"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, []string{tc.want}, looksOf(t, docxLooking(t, tc.body, styles)))
		})
	}
}

// The size of the body text is the default paragraph style's, then the document
// defaults', then the one of the format.
func TestWMLAppearance_BodySize(t *testing.T) {
	body := wp("", wr(`<w:sz w:val="28"/>`, "Text"))
	const normal = `<w:style w:type="paragraph" w:default="1" w:styleId="N"><w:name w:val="Normal"/></w:style>`
	for name, tc := range map[string]struct{ styles, want string }{
		"no styles":    {"", "Text {large}"},
		"the defaults": {`<w:docDefaults><w:rPrDefault><w:rPr><w:sz w:val="28"/></w:rPr></w:rPrDefault></w:docDefaults>` + normal, "Text"},
		"the style":    {plainStyles, "Text {large}"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, []string{tc.want}, looksOf(t, docxLooking(t, body, tc.styles)))
		})
	}
}

const gridStyle = `<w:style w:type="table" w:default="1" w:styleId="TableNormal"><w:name w:val="Normal Table"/></w:style>
<w:style w:type="table" w:styleId="Grid"><w:name w:val="Grid"/><w:basedOn w:val="TableNormal"/><w:tblPr><w:tblStyleRowBandSize w:val="1"/></w:tblPr>
<w:tblStylePr w:type="firstRow"><w:rPr><w:color w:val="FFFFFF" w:themeColor="background1"/></w:rPr><w:tcPr><w:shd w:val="clear" w:color="auto" w:fill="4472C4" w:themeFill="accent1"/></w:tcPr></w:tblStylePr>
<w:tblStylePr w:type="firstCol"><w:tcPr><w:shd w:val="clear" w:color="auto" w:fill="111111"/></w:tcPr></w:tblStylePr>
<w:tblStylePr w:type="nwCell"><w:tcPr><w:shd w:val="clear" w:color="auto" w:fill="222222"/></w:tcPr></w:tblStylePr>
<w:tblStylePr w:type="lastCol"><w:tcPr><w:shd w:val="clear" w:color="auto" w:fill="333333"/></w:tcPr></w:tblStylePr>
<w:tblStylePr w:type="lastRow"><w:tcPr><w:shd w:val="clear" w:color="auto" w:fill="444444"/></w:tcPr></w:tblStylePr>
<w:tblStylePr w:type="band1Horz"><w:tcPr><w:shd w:val="clear" w:color="auto" w:fill="D9E2F3" w:themeFill="accent1" w:themeFillTint="33"/></w:tcPr></w:tblStylePr></w:style>`

func wtbl(props string, rows ...string) string {
	return "<w:tbl><w:tblPr>" + props + `</w:tblPr><w:tblGrid><w:gridCol w:w="1"/><w:gridCol w:w="1"/><w:gridCol w:w="1"/></w:tblGrid>` + strings.Join(rows, "") + "</w:tbl>"
}

func wrow(cells ...string) string { return "<w:tr>" + strings.Join(cells, "") + "</w:tr>" }

func wcell(fill, props, content string) string {
	if fill != "" {
		props += `<w:shd w:val="clear" w:color="auto" w:fill="` + fill + `"/>`
	}
	if content == "" {
		content = "<w:p/>"
	} else if !strings.HasPrefix(content, "<") {
		content = wp("", wr("", content))
	}
	return "<w:tc><w:tcPr>" + props + "</w:tcPr>" + content + "</w:tc>"
}

func TestWMLAppearance_TableStyles(t *testing.T) {
	three := func(cells ...string) string { return wrow(cells...) }
	rows := []string{
		three(wcell("", "", "A1"), wcell("", "", "B1"), wcell("", "", "C1")),
		three(wcell("", "", "A2"), wcell("", "", "B2"), wcell("", "", "C2")),
		three(wcell("", "", "A3"), wcell("", "", "B3"), wcell("ABCDEF", "", "C3")),
		`<w:tr><w:trPr><w:cnfStyle w:val="010000000000"/></w:trPr>` + wcell("", "", "A4") + wcell("", "", "B4") + wcell("auto", "", "C4") + "</w:tr>",
	}
	style := `<w:tblStyle w:val="Grid"/>`
	const header = " {#ffffff(light1) cell #4472c4(accent1)}"
	// Word itself writes d9e2f3 for this tint: it rounds on the way.
	const banded = " {cell #dae3f3(accent1)}"
	for name, tc := range map[string]struct {
		look string
		want []string
	}{
		"a header row and bands": {`<w:tblLook w:val="0620"/>`, []string{
			"A1" + header, "B1" + header, "C1" + header, "A2", "B2", "C2", "A3", "B3", "C3 {cell #abcdef}",
			"A4 {cell #444444}", "B4 {cell #444444}", "C4"}},
		"bands": {`<w:tblLook w:val="0420"/>`, []string{
			"A1" + header, "B1" + header, "C1" + header, "A2" + banded, "B2" + banded, "C2" + banded, "A3", "B3", "C3 {cell #abcdef}",
			"A4 {cell #444444}", "B4 {cell #444444}", "C4"}},
		"columns": {`<w:tblLook w:val="0000" w:firstRow="1" w:firstColumn="1" w:lastColumn="1" w:noHBand="1" w:noVBand="1"/>`, []string{
			"A1 {#ffffff(light1) cell #222222}", "B1" + header, "C1 {#ffffff(light1) cell #333333}",
			"A2 {cell #111111}", "B2", "C2 {cell #333333}", "A3 {cell #111111}", "B3", "C3 {cell #abcdef}",
			"A4 {cell #111111}", "B4 {cell #444444}", "C4"}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, looksOf(t, docxLooking(t, wtbl(style+tc.look, rows...), plainStyles+gridStyle)))
		})
	}
}

func TestWMLAppearance_Cells(t *testing.T) {
	white := `<w:color w:val="FFFFFF"/>`
	merge := func(v string) string { return `<w:vMerge w:val="` + v + `"/>` }
	tests := map[string]struct {
		body string
		want []string
	}{
		"empty cells": {wtbl("",
			wrow(wcell("4472C4", "", ""), wcell("4472C4", "", "Name"), wcell("4472C4", "", "")),
			wrow(wcell("", "", "Lea"), wcell("FF0000", `<w:gridSpan w:val="2"/>`, "")),
			wrow(wcell("00FF00", "", ""), wcell("00FF00", "", ""), wcell("auto", "", ""))), []string{
			"Name {cell #4472c4} blank 1,1+1 #4472c4",
			"Lea blank 1,3+1 #4472c4 blank 2,2+2 #ff0000 blank 3,1+2 #00ff00"}},
		"merged cells": {wtbl("",
			wrow(wcell("FF0000", merge("restart"), "Long"), wcell("00FF00", merge("restart"), "")),
			wrow(wcell("FF0000", merge("continue"), ""), wcell("00FF00", merge("continue"), "")),
			wrow(wcell("", "", "Last"))), []string{
			"Long {cell #ff0000}", "Last blank 1,2+1 #00ff00 blank 2,2+1 #00ff00"}},
		"several paragraphs": {wtbl("", wrow(wcell("FF0000", "", wp("", wr("", "One"))+wp("<w:jc w:val=\"end\"/>", wr("", "Two"))))), []string{
			"One {cell #ff0000}", "Two {end cell #ff0000}"}},
		"a shading of the whole table": {wtbl(`<w:shd w:val="clear" w:color="auto" w:fill="EEEEEE"/>`, wrow(wcell("", "", "One"), wcell("FF0000", "", "Two"))), []string{
			"One {cell #eeeeee}", "Two {cell #ff0000}"}},
		"a table in a cell": {wtbl("", wrow(wcell("FF0000", "", wtbl("", wrow(wcell("", "", "In"), wcell("00FF00", "", "")))+"<w:p/>"), wcell("", "", "Out"))), []string{
			"In blank 1,2+1 #00ff00", "Out blank 1,1+1 #ff0000"}},
		"white text on a shading nobody can read": {wtbl("", wrow(
			"<w:tc><w:tcPr>"+`<w:shd w:val="horzStripe" w:color="000000" w:fill="333333"/>`+"</w:tcPr>"+wp("", wr(white, "One"))+
				wtbl("", wrow(wcell("", "", wp("", wr(white, "In")))))+"</w:tc>",
			wcell("000000", "", wp("", wr(white, "Two"))))), []string{
			"One", "In", "Two {#ffffff cell #000000}"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, looksOf(t, docxLooking(t, tc.body, plainStyles)))
		})
	}
}

// A document that says nothing of a look has none recorded, and a second read
// records the same as the first.
func TestWMLAppearance_Stable(t *testing.T) {
	data := docxLooking(t, wp(`<w:jc w:val="center"/>`, wr("", "Pay "), wr(`<w:color w:val="FF0000"/>`, "now"), wr(`<w:highlight w:val="cyan"/>`, " or "), wr("", "later"))+
		wtbl("", wrow(wcell("FF0000", "", "One"), wcell("00FF00", "", ""))), plainStyles)
	first, second := looksOf(t, data), looksOf(t, data)
	assert.Equal(t, []string{"Pay now or later {center} [now: #ff0000] [ or : on #00ffff]", "One {cell #ff0000} blank 1,2+1 #00ff00"}, first)
	assert.Equal(t, first, second)

	for _, b := range readBlocksWith(t, docxLooking(t, wp("", wr("", "Text"))+wtbl("", wrow(wcell("", "", "One"), wcell("", "", ""))), plainStyles), "x.docx", nil) {
		_, ok := b.Anno(model.AnnoAppearance)
		require.False(t, ok, b.SourceText())
		for _, o := range b.Overlays {
			require.NotEqual(t, model.OverlayAppearance, o.Type)
		}
	}
}

// A style takes something from a limited number of others, whatever the file
// names, and a table style has only the parts the standard lists.
func TestWMLLooks_StylesAreLimited(t *testing.T) {
	const n = 10 * maxStyleLinks
	var styles strings.Builder
	for i := range n {
		fmt.Fprintf(&styles, `<w:style w:type="paragraph" w:styleId="s%d"><w:basedOn w:val="s%d"/>`, i, i+1)
		if i == maxStyleLinks {
			styles.WriteString(`<w:pPr><w:jc w:val="center"/></w:pPr>`)
		}
		styles.WriteString(`</w:style>`)
	}
	styles.WriteString(`<w:style w:type="paragraph" w:styleId="a"><w:basedOn w:val="b"/></w:style><w:style w:type="paragraph" w:styleId="b"><w:basedOn w:val="a"/></w:style>` +
		`<w:style w:type="table" w:styleId="t"><w:tblStylePr w:type="firstRow"/><w:tblStylePr w:type="firstRow"/><w:tblStylePr w:type="other"/></w:style>`)
	w := readWMLLooks([]byte(`<w:styles `+nsWML+`>`+styles.String()+`</w:styles>`), nil)
	assert.Len(t, w.chain("s0", "paragraph"), maxStyleLinks)
	assert.Len(t, w.chain("a", "paragraph"), 2)
	assert.Empty(t, w.chain("s0", "table"))
	assert.Empty(t, w.styleLook("s0", "paragraph").align)
	assert.Equal(t, model.AlignCenter, w.styleLook("s1", "paragraph").align)
	assert.Len(t, w.styles["t"].parts, 1)
	for i := range 3 * mostRemembered {
		w.styleLook(fmt.Sprint("x", i), "paragraph")
	}
	assert.LessOrEqual(t, len(w.texts), mostRemembered)
}

// How a text looks is beside the text: an unedited document is written back as
// it was, a translation keeps the colours of its paragraph and its cell, and
// nothing a block is known by changes.
func TestWMLAppearance_WrittenBack(t *testing.T) {
	const white = `<w:color w:val="FFFFFF"/>`
	data := docxLooking(t, wp(`<w:jc w:val="center"/>`, wr("", "Pay "), wr(`<w:color w:val="FF0000"/><w:highlight w:val="yellow"/>`, "now"), wr("", " please"))+
		wp(`<w:shd w:val="clear" w:color="auto" w:fill="1F3864"/>`, wr(white+`<w:sz w:val="40"/>`, "Read this"))+
		wtbl("", wrow(wcell("4472C4", "", wp("", wr(white, "Name"))), wcell("4472C4", "", ""))), plainStyles)

	parts := readParts(t, data, "x.docx")
	assert.Equal(t, zipEntries(t, data), zipEntries(t, noSkeletonWrite(t, data, parts, "")))

	looks := 0
	for _, p := range parts {
		b, ok := p.Resource.(*model.Block)
		if !ok {
			continue
		}
		identity, revision := model.ComputeIdentity(b), model.RunsRevision(model.Variant("en"), b.SourceRuns())
		if !b.Appearance().IsZero() || len(b.TextLooks()) > 0 {
			looks++
		}
		b.SetTargetText("nb", "NB "+b.SourceText())
		bare := *b
		bare.Annotations, bare.Overlays = nil, nil
		assert.Equal(t, identity, model.ComputeIdentity(&bare))
		assert.Equal(t, revision, model.RunsRevision(model.Variant("en"), bare.SourceRuns()))
	}
	assert.Equal(t, 3, looks)

	translated := looksOf(t, noSkeletonWrite(t, data, parts, "nb"))
	assert.Equal(t, "NB Read this {#ffffff on #1f3864 x-large}", translated[1])
	assert.Equal(t, "NB Name {#ffffff cell #4472c4} blank 1,2+1 #4472c4", translated[2])
	assert.Contains(t, translated[0], "NB Pay now please {center")
}
