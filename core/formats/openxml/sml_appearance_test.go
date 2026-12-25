package openxml

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil/looktest"
	"github.com/neokapi/neokapi/core/model"
)

// smlBook is a workbook with the shared texts texts and one sheet of rows, whose
// stylesheet has styles in it.
func smlBook(t *testing.T, styles string, texts []string, rows ...string) []byte {
	t.Helper()
	const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	var sst strings.Builder
	for _, text := range texts {
		sst.WriteString("<si>" + text + "</si>")
	}
	return zipBytes(t, [][2]string{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>` +
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", relsOf(relTypeMainDoc, "xl/workbook.xml")},
		{"xl/workbook.xml", `<workbook ` + smlMain + ` xmlns:r="` + rel + `"><sheets><sheet name="Rota" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", relsOf(rel+"/worksheet", "worksheets/sheet1.xml", rel+"/sharedStrings", "sharedStrings.xml", relTypeStyles, "styles.xml", relTypeTheme, "theme/theme1.xml")},
		{"xl/theme/theme1.xml", officeTheme},
		{"xl/styles.xml", `<styleSheet ` + smlMain + `>` + styles + `</styleSheet>`},
		{"xl/sharedStrings.xml", `<sst ` + smlMain + `>` + sst.String() + `</sst>`},
		{"xl/worksheets/sheet1.xml", `<worksheet ` + smlMain + `><sheetData>` + strings.Join(rows, "") + `</sheetData></worksheet>`},
	})
}

// bookLooks leaves out the name of the sheet, which comes first.
func bookLooks(t *testing.T, data []byte) []string {
	t.Helper()
	lines := looktest.Lines(readBlocksWith(t, data, "x.xlsx", nil))
	require.NotEmpty(t, lines)
	require.Equal(t, "Rota", lines[0])
	return lines[1:]
}

// oneCell is a workbook with one text in one cell, whose style has the font, the
// fill and the alignment given. The normal font has 11 points and the colour of
// the theme's text.
func oneCell(t *testing.T, font, fill, align, text string) []byte {
	t.Helper()
	return smlBook(t,
		`<fonts><font><sz val="11"/><color theme="1"/></font><font>`+font+`</font></fonts>`+
			`<fills><fill><patternFill patternType="none"/></fill><fill>`+fill+`</fill></fills>`+
			`<cellStyleXfs><xf fontId="0"/></cellStyleXfs>`+
			`<cellXfs><xf fontId="0" fillId="0"/><xf fontId="1" fillId="1">`+align+`</xf></cellXfs>`+
			`<dxfs><dxf><font><color rgb="FF00FF00"/></font><fill><patternFill><bgColor rgb="FF00FF00"/></patternFill></fill></dxf></dxfs>`,
		[]string{text}, `<row r="1"><c r="A1" s="1" t="s"><v>0</v></c></row>`)
}

func TestSheetAppearance_Cells(t *testing.T) {
	const none = `<patternFill patternType="none"/>`
	solid := func(color string) string {
		return `<patternFill patternType="solid"><fgColor ` + color + `/></patternFill>`
	}
	tests := map[string]struct{ font, fill, align, want string }{
		"nothing stated":               {"", none, "", "Tide"},
		"a colour":                     {`<color rgb="FFFF0000"/>`, none, "", "Tide {#ff0000}"},
		"the colour of all text":       {`<color theme="1"/>`, none, "", "Tide"},
		"black by its value":           {`<color rgb="FF000000"/>`, none, "", "Tide"},
		"the window's text":            {`<color indexed="64"/>`, none, "", "Tide"},
		"left to the spreadsheet":      {`<color auto="1"/>`, none, "", "Tide"},
		"a theme colour":               {`<color theme="4"/>`, none, "", "Tide {#4472c4(accent1)}"},
		"a theme colour made lighter":  {`<color theme="4" tint="0.39997558519241921"/>`, none, "", "Tide {#8faadc(accent1)}"},
		"a theme colour made darker":   {`<color theme="4" tint="-0.249977111117893"/>`, none, "", "Tide {#2f5597(accent1)}"},
		"a theme colour nobody knows":  {`<color theme="40"/>`, none, "", "Tide"},
		"a colour of the palette":      {`<color indexed="10"/>`, none, "", "Tide {#ff0000}"},
		"one of the first eight":       {`<color indexed="4"/>`, none, "", "Tide {#0000ff}"},
		"past the palette":             {`<color indexed="99999999999999999999"/>`, none, "", "Tide"},
		"a value that is no colour":    {`<color rgb="red;background:url(//x)"/>`, none, "", "Tide"},
		"a long value":                 {`<color rgb="` + strings.Repeat("F", 5000) + `"/>`, none, "", "Tide"},
		"white on dark blue":           {`<color theme="0"/>`, solid(`rgb="FF1F3864"`), "", "Tide {#ffffff(light1) cell #1f3864}"},
		"usual text on yellow":         {`<color theme="1"/>`, solid(`rgb="FFFFFF00"`), "", "Tide {cell #ffff00}"},
		"white on nothing":             {`<color theme="0"/>`, none, "", "Tide"},
		"a white fill":                 {"", solid(`theme="0"`), "", "Tide"},
		"the window's background":      {"", solid(`indexed="65"`), "", "Tide"},
		"half of black on white":       {"", `<patternFill patternType="mediumGray"/>`, "", "Tide {cell #808080}"},
		"lines of red on yellow":       {"", `<patternFill patternType="lightUp"><fgColor rgb="FFFF0000"/><bgColor rgb="FFFFFF00"/></patternFill>`, "", "Tide {cell #ffbf00}"},
		"white on a gradient":          {`<color theme="0"/>`, `<gradientFill><stop position="0"><color rgb="FF000000"/></stop></gradientFill>`, "", "Tide"},
		"red on a pattern of no name":  {`<color rgb="FFFF0000"/>`, `<patternFill patternType="dots"><fgColor rgb="FF000000"/></patternFill>`, "", "Tide"},
		"white on a fill of no colour": {`<color theme="0"/>`, `<patternFill patternType="solid"/>`, "", "Tide"},
		"a small text":                 {`<sz val="8"/>`, none, "", "Tide {small}"},
		"a big text":                   {`<sz val="22"/>`, none, "", "Tide {xx-large}"},
		"about the usual size":         {`<sz val="12"/>`, none, "", "Tide"},
		"a size that is none":          {`<sz val="-4"/>`, none, "", "Tide"},
		"a size past the largest":      {`<sz val="1e300"/>`, none, "", "Tide"},
		"in the middle":                {"", none, `<alignment horizontal="center"/>`, "Tide {center}"},
		"to the right":                 {"", none, `<alignment horizontal="right"/>`, "Tide {end}"},
		"to the left":                  {"", none, `<alignment horizontal="left"/>`, "Tide"},
		"to the left, from the right":  {"", none, `<alignment horizontal="left" readingOrder="2"/>`, "Tide {end}"},
		"justified":                    {"", none, `<alignment horizontal="justify"/>`, "Tide {justify}"},
		"by its kind":                  {"", none, `<alignment horizontal="general"/>`, "Tide"},
		"an alignment of no name":      {"", none, `<alignment horizontal="red;}"/>`, "Tide"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, []string{tt.want}, bookLooks(t, oneCell(t, tt.font, tt.fill, tt.align, "<t>Tide</t>")))
		})
	}
}

// A side of the page is the start or the end of a line by the direction the text
// runs in, which is that of its first letter where the cell does not say.
func TestSheetAppearance_SidesFollowTheText(t *testing.T) {
	const none, left, right = `<patternFill patternType="none"/>`, `<alignment horizontal="left"/>`, `<alignment horizontal="right"/>`
	hebrew := "2026: גאות"
	for _, tt := range []struct{ align, text, want string }{
		{left, hebrew, hebrew + " {end}"},
		{right, hebrew, hebrew},
		{`<alignment horizontal="right" readingOrder="1"/>`, hebrew, hebrew + " {end}"},
		{right, "2026", "2026 {end}"},
		{left, strings.Repeat("1", 300) + hebrew, strings.Repeat("1", 300) + hebrew},
	} {
		assert.Equal(t, []string{tt.want}, bookLooks(t, oneCell(t, "", none, tt.align, "<t>"+tt.text+"</t>")), "%s of %s", tt.align, tt.text)
	}
}

// A part of a text can have a font of its own. One that states no colour has the
// usual one, whatever its cell has.
func TestSheetAppearance_PartsOfAText(t *testing.T) {
	const none, dark = `<patternFill patternType="none"/>`, `<patternFill patternType="solid"><fgColor rgb="FF1F3864"/></patternFill>`
	run := func(props, text string) string {
		return `<r><rPr>` + props + `</rPr><t xml:space="preserve">` + text + `</t></r>`
	}
	plain := func(text string) string { return `<r><t xml:space="preserve">` + text + `</t></r>` }
	const red, green, usual = `<color rgb="FFFF0000"/>`, `<color rgb="FF00B050"/>`, `<color theme="1"/>`
	tests := map[string]struct{ font, fill, text, want string }{
		"one word":                  {"", none, plain("High ") + run("<sz val=\"11\"/>"+red, "tide") + plain(" at noon"), "High tide at noon [tide: #ff0000]"},
		"all of it":                 {"", none, run(red, "High ") + run("<b/>"+red, "tide"), "High tide {#ff0000}"},
		"the first in the cell's":   {green, none, plain("High ") + run(red, "tide"), "High tide [High : #00b050] [tide: #ff0000]"},
		"a font without a colour":   {green, none, plain("High ") + run(`<sz val="11"/>`, "tide"), "High tide [High : #00b050]"},
		"a size of its own":         {`<sz val="22"/>`, none, plain("High ") + run(`<sz val="11"/>`, "tide"), "High tide [High : xx-large]"},
		"in the cell's size":        {`<sz val="22"/>`, none, plain("High ") + run(usual, "tide"), "High tide {xx-large}"},
		"on a dark cell":            {`<color theme="0"/>`, dark, plain("High ") + run(red, "tide"), "High tide {cell #1f3864} [High : #ffffff(light1)] [tide: #ff0000]"},
		"on a cell nobody can tell": {"", `<gradientFill/>`, plain("High ") + run(red, "tide"), "High tide"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, []string{tt.want}, bookLooks(t, oneCell(t, tt.font, tt.fill, "", tt.text)))
		})
	}
}

// A cell looks as its own style says, whatever the other cells of its text look
// like, and a text without a cell looks like nothing.
func TestSheetAppearance_EachCellItsOwn(t *testing.T) {
	const fill = `<fill><patternFill patternType="solid"><fgColor rgb="%s"/></patternFill></fill>`
	styles := `<fonts><font><sz val="10"/></font><font><sz val="10"/><color rgb="FFFFFFFF"/></font></fonts>` +
		`<fills><fill><patternFill patternType="none"/></fill>` + fmt.Sprintf(fill, "FF1F3864") + fmt.Sprintf(fill, "FFFFC7CE") + `</fills>` +
		`<cellXfs><xf fontId="0" fillId="0"/><xf fontId="1" fillId="1"/><xf fontId="0" fillId="2"><alignment horizontal="right"/></xf><xf fontId="0" fillId="99"/></cellXfs>`
	rich := `<r><t xml:space="preserve">On </t></r><r><rPr><color rgb="FFFF0000"/></rPr><t>call</t></r>`
	red := `<r><rPr><color rgb="FFFF0000"/></rPr><t>Off</t></r>`
	data := smlBook(t, styles, []string{"<t>Day</t>", rich, red, "<t>Nobody</t>"},
		`<row r="1"><c r="A1" s="1" t="s"><v>0</v></c><c r="B1" s="2" t="s"><v>0</v></c><c r="C1" t="s"><v>0</v></c></row>`,
		`<row r="2"><c r="A2" t="s"><v>1</v></c><c r="B2" s="2" t="s"><v>1</v></c><c r="C2" s="2" t="s"><v>2</v></c><c r="D2" s="0" t="s"><v>2</v></c></row>`,
		`<row r="3"><c r="A3" s="2"><v>7</v></c><c r="B3" s="1" t="inlineStr"><is><t>Now</t></is></c><c r="C3" s="1" t="inlineStr"><is>`+rich+`</is></c><c r="D3" s="3"><v>8</v></c><c r="E3" s="-1"><v>9</v></c><c r="F3" s="2"/></row>`)
	assert.Equal(t, []string{
		"Day {#ffffff cell #1f3864}", "Day {end cell #ffc7ce}", "Day",
		"On call [call: #ff0000]", "On call {end cell #ffc7ce}", "Off {end #ff0000 cell #ffc7ce}", "Off {#ff0000}",
		"7 {end cell #ffc7ce}", "Now {#ffffff cell #1f3864}", "On call {cell #1f3864} [On : #ffffff] [call: #ff0000]", "8", "9",
		"Nobody",
	}, bookLooks(t, data))
}

// A workbook can have a palette of its own, and its numbers go on in the usual one.
func TestSheetAppearance_AnOwnPalette(t *testing.T) {
	styles := `<fonts><font/><font><color indexed="1"/></font><font><color indexed="10"/></font><font><color indexed="2"/></font></fonts>` +
		`<cellXfs><xf fontId="1"/><xf fontId="2"/><xf fontId="3"/></cellXfs>` +
		`<colors><indexedColors><rgbColor rgb="00000000"/><rgbColor rgb="00123456"/><rgbColor rgb="none"/></indexedColors><mruColors><color rgb="FF00FF00"/></mruColors></colors>`
	data := smlBook(t, styles, nil, `<row r="1"><c r="A1" s="0"><v>1</v></c><c r="B1" s="1"><v>2</v></c><c r="C1" s="2"><v>3</v></c></row>`)
	assert.Equal(t, []string{"1 {#123456}", "2 {#ff0000}", "3"}, bookLooks(t, data))
}

// Every byte of a workbook that has colours goes back, two reads of it give the
// same looks, and neither a key nor a revision knows about them.
func TestSheetAppearance_WrittenBack(t *testing.T) {
	data := oneCell(t, `<color rgb="FFFF0000"/>`, `<patternFill patternType="solid"><fgColor rgb="FFFFFF00"/></patternFill>`, `<alignment horizontal="center"/>`,
		`<r><t xml:space="preserve">High </t></r><r><rPr><sz val="22"/><color rgb="FF0000FF"/></rPr><t>tide</t></r>`)
	parts := readParts(t, data, "x.xlsx")
	assert.Equal(t, zipEntries(t, data), zipEntries(t, noSkeletonWrite(t, data, parts, "")))
	first, second := bookLooks(t, data), bookLooks(t, data)
	assert.Equal(t, []string{"High tide {center cell #ffff00} [High : #ff0000] [tide: #0000ff xx-large]"}, first)
	assert.Equal(t, first, second)

	for _, p := range parts {
		b, ok := p.Resource.(*model.Block)
		if !ok {
			continue
		}
		bare := *b
		bare.Annotations, bare.Overlays = nil, nil
		assert.Equal(t, model.ComputeIdentity(b), model.ComputeIdentity(&bare))
		b.SetTargetText("nb", "NB "+b.SourceText())
	}
	translated := bookLooks(t, noSkeletonWrite(t, data, parts, "nb"))
	require.Len(t, translated, 1)
	assert.Contains(t, translated[0], "{center", "a cell keeps its own look")
}

// A stylesheet past what a spreadsheet takes is read as far as that.
func TestCellStyles_AreLimited(t *testing.T) {
	const more = mostStyles + 10
	s := &cellStyles{numFmts: map[int]string{}}
	s.parseStylesheet(strings.NewReader(`<styleSheet><fonts>` + strings.Repeat(`<font><sz val="8"/></font>`, more) + `</fonts><fills>` +
		strings.Repeat(`<fill><patternFill patternType="none"/></fill>`, more) + `</fills><cellXfs>` + strings.Repeat(`<xf numFmtId="14"/>`, more) +
		`</cellXfs><colors><indexedColors>` + strings.Repeat(`<rgbColor rgb="00112233"/>`, more) + `</indexedColors></colors></styleSheet>`))
	assert.Len(t, s.fonts, mostStyles)
	assert.Len(t, s.fills, mostStyles)
	assert.Len(t, s.xfs, mostStyles)
	assert.Len(t, s.palette, 64)
	assert.Equal(t, cellLook{}, s.look(strconv.Itoa(mostStyles)))
	assert.InDelta(t, 8, s.fonts[mostStyles-1].size, 0)
}
