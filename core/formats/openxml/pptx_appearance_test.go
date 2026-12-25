package openxml

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

const nsDeck = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`

// deck is the parts of a one-slide presentation. Its master has blue titles of 44
// points, a body of 28 and 24 points in dark grey, and a text outside a
// placeholder has 18 points.
type deck struct {
	slide, over, layout, tables, theme, clrMap string
}

const lightMap = `bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"`
const darkMap = `bg1="dk1" tx1="lt1" bg2="dk2" tx2="lt2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"`

func deckTheme(t *testing.T) string {
	t.Helper()
	i, j := strings.Index(officeTheme, "<a:fmtScheme"), strings.Index(officeTheme, "</a:themeElements>")
	require.Positive(t, i)
	return officeTheme[:i] + `<a:fmtScheme name="Office"><a:fillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill>` +
		`<a:gradFill><a:gsLst><a:gs pos="0"><a:schemeClr val="phClr"/></a:gs></a:gsLst></a:gradFill>` +
		`<a:solidFill><a:schemeClr val="phClr"><a:shade val="50000"/></a:schemeClr></a:solidFill></a:fillStyleLst>` +
		`<a:bgFillStyleLst><a:solidFill><a:srgbClr val="FF0000"/></a:solidFill></a:bgFillStyleLst></a:fmtScheme>` + officeTheme[j:]
}

func (d deck) bytes(t *testing.T) []byte {
	t.Helper()
	or := func(v, instead string) string {
		if v == "" {
			return instead
		}
		return v
	}
	style := func(level int, size, more, fill string) string {
		return fmt.Sprintf(`<a:lvl%dpPr %s><a:defRPr sz="%s">%s</a:defRPr></a:lvl%dpPr>`, level, more, size, fill, level)
	}
	const grey = `<a:solidFill><a:schemeClr val="tx1"><a:lumMod val="75000"/><a:lumOff val="25000"/></a:schemeClr></a:solidFill>`
	return zipBytes(t, [][2]string{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/></Types>`},
		{"_rels/.rels", relsOf(relTypeMainDoc, "ppt/presentation.xml")},
		{"ppt/presentation.xml", `<p:presentation ` + nsDeck + `><p:defaultTextStyle><a:defPPr><a:defRPr lang="en-US"/></a:defPPr>` + style(1, "1800", `algn="l"`, `<a:solidFill><a:schemeClr val="tx1"/></a:solidFill>`) + `</p:defaultTextStyle></p:presentation>`},
		{"ppt/_rels/presentation.xml.rels", relsOf(relTypeSlideMaster, "slideMasters/slideMaster1.xml", relTypeSlide, "slides/slide1.xml", relTypeTableStyles, "tableStyles.xml")},
		{"ppt/slides/_rels/slide1.xml.rels", relsOf(relTypeSlideLayout, "../slideLayouts/slideLayout1.xml")},
		{"ppt/slideLayouts/_rels/slideLayout1.xml.rels", relsOf(relTypeSlideMaster, "../slideMasters/slideMaster1.xml")},
		{"ppt/slideMasters/_rels/slideMaster1.xml.rels", relsOf(relTypeSlideLayout, "../slideLayouts/slideLayout1.xml", relTypeTheme, "../theme/theme1.xml")},
		{"ppt/theme/theme1.xml", or(d.theme, deckTheme(t))},
		{"ppt/tableStyles.xml", `<a:tblStyleLst ` + nsDeck + `>` + d.tables + `</a:tblStyleLst>`},
		{"ppt/slides/slide1.xml", `<p:sld ` + nsDeck + `><p:cSld><p:spTree>` + d.slide + `</p:spTree></p:cSld>` + d.over + `</p:sld>`},
		{"ppt/slideLayouts/slideLayout1.xml", `<p:sldLayout ` + nsDeck + `><p:cSld><p:spTree>` + d.layout + `</p:spTree></p:cSld></p:sldLayout>`},
		{"ppt/slideMasters/slideMaster1.xml", `<p:sldMaster ` + nsDeck + `><p:cSld><p:spTree>` + psp(`type="title"`, "", "", "", "") + psp(`type="body" idx="1"`, "", "", "", "") + `</p:spTree></p:cSld><p:clrMap ` + or(d.clrMap, lightMap) + `/><p:txStyles><p:titleStyle>` +
			style(1, "4400", "", `<a:solidFill><a:schemeClr val="accent1"/></a:solidFill>`) + `</p:titleStyle><p:bodyStyle>` + style(1, "2800", "", grey) + style(2, "2400", "", grey) + `</p:bodyStyle></p:txStyles></p:sldMaster>`},
	})
}

// psp is a shape: a placeholder with ph, its fill, its style, its list style and
// its paragraphs.
func psp(ph, fill, style, list string, paragraphs ...string) string {
	if ph != "" {
		ph = `<p:ph ` + ph + `/>`
	}
	if style != "" {
		style = `<p:style>` + style + `</p:style>`
	}
	return `<p:sp><p:nvSpPr><p:cNvPr id="2" name="s"/><p:cNvSpPr/><p:nvPr>` + ph + `</p:nvPr></p:nvSpPr><p:spPr>` + fill +
		`<a:ln><a:solidFill><a:srgbClr val="00FF00"/></a:solidFill></a:ln></p:spPr>` + style +
		`<p:txBody><a:bodyPr/><a:lstStyle>` + list + `</a:lstStyle>` + strings.Join(paragraphs, "") + `</p:txBody></p:sp>`
}

func pp(props string, runs ...string) string {
	if props != "" {
		props = `<a:pPr ` + props + `/>`
	}
	return `<a:p>` + props + strings.Join(runs, "") + `</a:p>`
}

func pr(attrs, children, text string) string {
	return `<a:r><a:rPr lang="en-US" ` + attrs + `>` + children + `</a:rPr><a:t>` + text + `</a:t></a:r>`
}

func solid(color string) string {
	if strings.HasPrefix(color, "<") {
		return `<a:solidFill>` + color + `</a:solidFill>`
	}
	return `<a:solidFill><a:srgbClr val="` + color + `"/></a:solidFill>`
}

func theme1(name string, changes ...string) string {
	return `<a:schemeClr val="` + name + `">` + strings.Join(changes, "") + `</a:schemeClr>`
}

func TestSlideAppearance_Text(t *testing.T) {
	red := solid("FF0000")
	tests := map[string]struct{ slide, want string }{
		"a title has the look of its kind":       {psp(`type="title"`, "", "", "", pp("", pr("", "", "Tides"))), "Tides {#4472c4(accent1)}"},
		"a title in one of the sizes of a title": {psp(`type="ctrTitle"`, "", "", `<a:lvl1pPr algn="ctr"><a:defRPr sz="6000"/></a:lvl1pPr>`, pp("", pr("", "", "Tides"))), "Tides {center #4472c4(accent1)}"},
		"a word of a title":                      {psp(`type="title"`, "", "", "", pp("", pr("", red, "High"), pr(`sz="2000"`, "", " tide"))), "High tide [High: #ff0000] [ tide: #4472c4(accent1) x-small]"},
		"the text of the body":                   {psp(`idx="1"`, "", "", "", pp("", pr("", "", "Low"))), "Low"},
		"a lower level of the body":              {psp(`idx="1"`, "", "", "", pp(`lvl="1"`, pr("", "", "Low"))), "Low"},
		"one word":                               {psp(`idx="1"`, "", "", "", pp("", pr("", "", "Pay "), pr("", red, "now"), pr("", "", " all"))), "Pay now all [now: #ff0000]"},
		"a text box":                             {psp("", "", "", "", pp("", pr("", "", "Low"))), "Low"},
		"a large text box":                       {psp("", "", "", "", pp("", pr(`sz="3600"`, "", "Low"))), "Low {xx-large}"},
		"highlighted":                            {psp("", "", "", "", pp("", pr("", "", "a "), pr("", `<a:highlight><a:srgbClr val="FFFF00"/></a:highlight>`, "b"))), "a b [b: on #ffff00]"},
		"right to left":                          {psp("", "", "", "", pp(`algn="r" rtl="1"`, pr("", "", "Low"))), "Low"},
		"right to left at the other side":        {psp("", "", "", "", pp(`algn="l" rtl="1"`, pr("", "", "Low"))), "Low {end}"},
		"at the right":                           {psp("", "", "", "", pp(`algn="r"`, pr("", "", "Low"))), "Low {end}"},
		"a link":                                 {psp("", "", "", "", pp("", pr("", red+`<a:hlinkClick r:id="rId9"/>`, "Low"))), "Low"},
		"text that is a gradient":                {psp("", "", "", "", pp("", pr("", `<a:gradFill><a:gsLst/></a:gradFill>`, "Low"))), "Low"},

		"white on a shape":                      {psp("", solid(theme1("accent2")), "", "", pp("", pr("", solid("FFFFFF"), "Low"))), "Low {#ffffff on #ed7d31(accent2)}"},
		"a drawn shape and its style":           {psp("", "", `<a:lnRef idx="2"><a:schemeClr val="accent2"/></a:lnRef><a:fillRef idx="1"><a:schemeClr val="accent1"/></a:fillRef><a:fontRef idx="minor"><a:schemeClr val="lt1"/></a:fontRef>`, "", pp("", pr("", "", "Low"))), "Low {#ffffff(light1) on #4472c4(accent1)}"},
		"a fill of the theme in half the light": {psp("", "", `<a:fillRef idx="3"><a:srgbClr val="FFFFFF"/></a:fillRef>`, "", pp("", pr("", "", "Low"))), "Low {on #bcbcbc}"},
		"a gradient of the theme":               {psp("", "", `<a:fillRef idx="2"><a:schemeClr val="accent1"/></a:fillRef><a:fontRef idx="minor"><a:schemeClr val="accent2"/></a:fontRef>`, "", pp("", pr("", "", "Low"))), "Low"},
		"a shape without a fill":                {psp("", `<a:noFill/>`, `<a:fillRef idx="1"><a:schemeClr val="accent1"/></a:fillRef>`, "", pp("", pr("", red, "Low"))), "Low {#ff0000}"},
		"red on a picture":                      {psp("", `<a:blipFill/>`, "", "", pp("", pr("", red, "Low"))), "Low"},
		"red on a shape one can see through":    {psp("", solid(`<a:srgbClr val="000000"><a:alpha val="40000"/></a:srgbClr>`), "", "", pp("", pr("", red, "Low"))), "Low"},
		"a shape in the colour of the slide":    {psp("", solid("FFFFFF"), "", "", pp("", pr("", solid("000000"), "Low"))), "Low"},
		"white beside a shape nobody named":     {psp("", "", "", "", pp("", pr("", solid("FFFFFF"), "Low"))), "Low"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := looksOf(t, deck{slide: tc.slide}.bytes(t))
			require.Len(t, got, 1)
			assert.Equal(t, tc.want, got[0])
		})
	}
}

// A placeholder takes from the one of its layout, by its number and then by its
// type, and from the one of the master.
func TestSlideAppearance_Layout(t *testing.T) {
	layout := psp(`type="body" idx="7"`, solid("1F3864"), "", `<a:lvl1pPr algn="ctr"><a:defRPr sz="1400">`+solid("FFFF00")+`</a:defRPr></a:lvl1pPr>`) +
		psp(`type="subTitle" idx="8"`, "", "", `<a:lvl1pPr algn="r"/>`)
	d := deck{layout: layout, slide: psp(`idx="7"`, "", "", "", pp("", pr("", "", "By number"))) +
		psp(`type="subTitle" idx="99"`, "", "", "", pp("", pr("", "", "By type"))) +
		psp(`idx="7"`, "", "", `<a:lvl1pPr algn="l"/>`, pp("", pr("", solid("FF0000"), "Its own")))}
	assert.Equal(t, []string{
		"By number {center #ffff00 on #1f3864 x-small}",
		"By type {end}",
		"Its own {#ff0000 on #1f3864 x-small}",
	}, looksOf(t, d.bytes(t)))
}

// The colour names of a dark deck stand for the other colours of the theme.
func TestSlideAppearance_DarkDeck(t *testing.T) {
	body := func(color string) string { return psp("", "", "", "", pp("", pr("", solid(color), "Low"))) }
	assert.Equal(t, []string{"Low", "Low {#ffff00}"}, looksOf(t, deck{clrMap: darkMap, slide: body(theme1("tx1")) + body("FFFF00")}.bytes(t)))

	// The slide says so itself, after its text.
	over := `<p:clrMapOvr><a:overrideClrMapping ` + strings.Replace(darkMap, `accent1="accent1"`, `accent1="accent2"`, 1) + `/></p:clrMapOvr>`
	assert.Equal(t, []string{"Low {#ed7d31(accent2)}"}, looksOf(t, deck{over: over, slide: body(theme1("accent1"))}.bytes(t)))
}

func TestSlideAppearance_Colors(t *testing.T) {
	tests := map[string]string{
		`<a:srgbClr val="ff8000"/>`:                                         "#ff8000",
		theme1("accent1", `<a:lumMod val="50000"/>`):                        "#203864(accent1)",
		theme1("accent1", `<a:lumMod val="20000"/><a:lumOff val="80000"/>`): "#dae3f3(accent1)",
		theme1("accent1", `<a:tint val="40%"/>`):                            "#cfd5ea(accent1)",
		theme1("accent1", `<a:shade val="50000"/>`):                         "#2f528f(accent1)",
		theme1("tx2"): "#44546a(dark2)",
		`<a:sysClr val="highlight" lastClr="3399FF"/>`:                   "#3399ff",
		`<a:prstClr val="dkGoldenrod"/>`:                                 "#b8860b",
		`<a:prstClr val="medSeaGreen"/>`:                                 "#3cb371",
		`<a:scrgbClr r="100000" g="50000" b="0"/>`:                       "#ffbc00",
		`<a:hslClr hue="7200000" sat="100000" lum="25000"/>`:             "#008000",
		theme1("accent1", `<a:gamma/>`):                                  "",
		theme1("accent9"):                                                "",
		`<a:prstClr val="red;background:url(//x)"/>`:                     "",
		`<a:srgbClr val="FF0000;position:fixed"/>`:                       "",
		`<a:srgbClr val="` + strings.Repeat("F", 5000) + `"/>`:           "",
		`<a:hslClr hue="-1" sat="NaN" lum="Inf"/>`:                       "",
		theme1("accent1", strings.Repeat(`<a:lumMod val="99000"/>`, 50)): "",
	}
	for color, want := range tests {
		got := looksOf(t, deck{slide: psp("", "", "", "", pp("", pr("", solid(color), "Low")))}.bytes(t))
		if want != "" {
			want = " {" + want + "}"
		}
		assert.Equal(t, []string{"Low" + want}, got, color[:min(len(color), 80)])
	}
}

// A theme can refer to its own fills. Such a fill is none anybody can tell, and
// the colour that was chosen for it is left out with it.
func TestSlideAppearance_ThemeFillsThatReferToFills(t *testing.T) {
	const own = `<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`
	ref := func(idx int) string {
		return fmt.Sprintf(`<a:fillRef idx="%d"><a:schemeClr val="phClr"/></a:fillRef>`, idx)
	}
	theme := func(fills string) string {
		before, after, ok := strings.Cut(deckTheme(t), `<a:fillStyleLst>`+own)
		require.True(t, ok)
		return before + `<a:fillStyleLst>` + fills + after
	}
	shape := func(idx int) string {
		style := fmt.Sprintf(`<a:fillRef idx="%d"><a:schemeClr val="accent1"/></a:fillRef><a:fontRef idx="minor"><a:schemeClr val="accent2"/></a:fontRef>`, idx)
		return psp("", "", style, "", pp("", pr("", "", "Low")))
	}
	for name, fills := range map[string]string{
		"itself":           ref(1) + ref(1),
		"each other":       ref(2) + ref(1),
		"a colour of them": ref(3) + own,
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, []string{"Low"}, looksOf(t, deck{theme: theme(fills), slide: shape(1)}.bytes(t)))
		})
	}
	assert.Equal(t, []string{"Low {#ed7d31(accent2) on #4472c4(accent1)}"}, looksOf(t, deck{theme: theme(own), slide: shape(1)}.bytes(t)))
}

// However many slides, layouts and masters name a part, it is opened once.
func TestDeckLooks_OpensAPartOnce(t *testing.T) {
	const slides = 50
	info := &containerInfo{mainDocumentPart: "ppt/presentation.xml", relationships: map[string][]relationship{
		"ppt/_rels/presentation.xml.rels": {{Type: relTypeTableStyles, Part: "ppt/tableStyles.xml"}},
	}}
	for i := range slides {
		name := func(kind string, n int) string { return fmt.Sprintf("ppt/%ss/%s%d.xml", kind, kind, n) }
		link := func(from, relType, to string) {
			info.relationships[partRelsPath(from)] = append(info.relationships[partRelsPath(from)], relationship{Type: relType, Part: to})
		}
		link(name("slide", i), relTypeSlideLayout, name("slideLayout", i/2))
		link(name("slideLayout", i/2), relTypeSlideMaster, name("slideMaster", i/4))
		link(name("slideMaster", i/4), relTypeTheme, "ppt/theme/theme1.xml")
	}
	opened := map[string]int{}
	d := readDeckLooks(info, func(part string) []byte {
		opened[part]++
		return []byte(officeTheme)
	})
	for range 2 {
		for i := range slides {
			require.NotNil(t, d.slide(fmt.Sprintf("ppt/slides/slide%d.xml", i), nil))
		}
	}
	assert.Len(t, opened, 2+25+13+1)
	for part, times := range opened {
		assert.Equal(t, 1, times, part)
	}
}

const tideTable = `<a:tblStyle styleId="{T}" styleName="Tide"><a:wholeTbl><a:tcTxStyle><a:fontRef idx="minor"><a:prstClr val="black"/></a:fontRef><a:schemeClr val="dk1"/></a:tcTxStyle><a:tcStyle><a:tcBdr><a:left><a:ln><a:solidFill><a:schemeClr val="accent2"/></a:solidFill></a:ln></a:left></a:tcBdr><a:fill><a:solidFill><a:srgbClr val="EEEEEE"/></a:solidFill></a:fill></a:tcStyle></a:wholeTbl>` +
	`<a:band1H><a:tcStyle><a:fill><a:solidFill><a:srgbClr val="CCCCCC"/></a:solidFill></a:fill></a:tcStyle></a:band1H>` +
	`<a:lastRow><a:tcStyle><a:fill><a:solidFill><a:srgbClr val="999999"/></a:solidFill></a:fill></a:tcStyle></a:lastRow>` +
	`<a:firstRow><a:tcTxStyle b="on"><a:schemeClr val="lt1"/></a:tcTxStyle><a:tcStyle><a:fillRef idx="1"><a:schemeClr val="accent1"/></a:fillRef></a:tcStyle></a:firstRow></a:tblStyle>`

func ptable(props, style string, columns int, rows ...string) string {
	if style != "" {
		style = `<a:tableStyleId>` + style + `</a:tableStyleId>`
	}
	return `<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="4" name="t"/><p:nvPr><p:ph idx="1"/></p:nvPr></p:nvGraphicFramePr><a:graphic><a:graphicData><a:tbl><a:tblPr ` + props + `>` + style + `</a:tblPr><a:tblGrid>` +
		strings.Repeat(`<a:gridCol w="100"/>`, columns) + `</a:tblGrid>` + strings.Join(rows, "") + `</a:tbl></a:graphicData></a:graphic></p:graphicFrame>`
}

func ptr(cells ...string) string { return `<a:tr h="10">` + strings.Join(cells, "") + `</a:tr>` }

func ptc(attrs, fill string, paragraphs ...string) string {
	if len(paragraphs) == 0 {
		paragraphs = []string{"<a:p><a:endParaRPr/></a:p>"}
	}
	return `<a:tc ` + attrs + `><a:txBody><a:bodyPr/>` + strings.Join(paragraphs, "") + `</a:txBody><a:tcPr><a:lnL><a:solidFill><a:srgbClr val="00FF00"/></a:solidFill></a:lnL>` + fill + `</a:tcPr></a:tc>`
}

func TestSlideAppearance_Tables(t *testing.T) {
	text := func(s string) string { return pp("", pr("", "", s)) }
	tests := map[string]struct {
		slide string
		want  []string
	}{
		"the parts of a table style, and empty cells": {
			ptable(`firstRow="1" lastRow="1" bandRow="1"`, "{T}", 2,
				ptr(ptc("", ""), ptc("", "", text("Gate"))), ptr(ptc("", "", text("West")), ptc("", "")), ptr(ptc("", "", text("East")), ptc("", "", text("Shut"))), ptr(ptc("", "", text("All")), ptc("", ""))),
			[]string{
				"Gate {#ffffff(light1) cell #4472c4(accent1)} blank 1,1+1 #4472c4",
				"West {cell #cccccc}", "East {cell #eeeeee} blank 2,2+1 #cccccc", "Shut {cell #eeeeee}", "All {cell #999999} blank 4,2+1 #999999",
			},
		},
		"the fill of a cell stands after its text": {
			ptable("", "", 1, ptr(ptc("", solid("1F3864"), pp("", pr("", solid("FFFFFF"), "One")), pp(`algn="ctr"`, pr("", "", "Two"))))),
			[]string{"One {#ffffff cell #1f3864}", "Two {center cell #1f3864}"},
		},
		"a style the file does not describe": {
			ptable(`firstRow="1"`, "{5C22544A-7EE6-4342-B048-85BDC9FD1C3A}", 2, ptr(ptc("", "", pp("", pr("", solid("FFFF00"), "One"))), ptc("", solid("1F3864"), pp("", pr("", solid("FFFF00"), "Two"))))),
			[]string{"One", "Two {#ffff00 cell #1f3864}"},
		},
		"an empty cell that spans others": {
			ptable("", "", 3, ptr(ptc(`gridSpan="2" rowSpan="2"`, solid("1F3864")), ptc(`hMerge="1"`, solid("FF0000")), ptc("", "", text("A"))),
				ptr(ptc(`gridSpan="2" vMerge="1"`, solid("FF0000")), ptc(`hMerge="1" vMerge="1"`, solid("FF0000")), ptc("", "", text("B")))),
			[]string{"A blank 1,1+2 #1f3864", "B blank 2,1+2 #1f3864"},
		},
		"a cell with text that spans others": {
			ptable("", "", 2, ptr(ptc(`rowSpan="2"`, solid("1F3864"), text("A")), ptc("", "", text("B"))), ptr(ptc(`vMerge="1"`, solid("1F3864")), ptc("", "", text("C")))),
			[]string{"A {cell #1f3864}", "B", "C"},
		},
		"after the table": {
			ptable("", "", 1, ptr(ptc("", solid("1F3864"), text("A")))) + psp("", "", "", "", text("B")),
			[]string{"A {cell #1f3864}", "B"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, looksOf(t, deck{slide: tc.slide, tables: tideTable}.bytes(t)))
		})
	}
}

// Every byte of a deck that has colours goes back, two reads of it give the same
// looks, and neither a key nor a revision knows about them.
func TestSlideAppearance_WrittenBack(t *testing.T) {
	data := deck{tables: tideTable, slide: psp(`type="title"`, "", "", "", pp(`algn="ctr"`, pr("", solid("FF0000"), "High"), pr("", "", " tide"))) +
		ptable(`firstRow="1"`, "{T}", 2, ptr(ptc("", ""), ptc("", "", pp("", pr("", "", "Gate"))))),
	}.bytes(t)
	parts := readParts(t, data, "x.pptx")
	assert.Equal(t, zipEntries(t, data), zipEntries(t, noSkeletonWrite(t, data, parts, "")))
	first, second := looksOf(t, data), looksOf(t, data)
	assert.Equal(t, first, second)

	for _, p := range parts {
		b, ok := p.Resource.(*model.Block)
		if !ok {
			continue
		}
		assert.False(t, b.Appearance().IsZero() && len(b.TextLooks()) == 0, b.SourceText())
		bare := *b
		bare.Annotations, bare.Overlays = nil, nil
		assert.Equal(t, model.ComputeIdentity(b), model.ComputeIdentity(&bare))
		b.SetTargetText("nb", "NB "+b.SourceText())
	}
	translated := looksOf(t, noSkeletonWrite(t, data, parts, "nb"))
	assert.Equal(t, "NB Gate {#ffffff(light1) cell #4472c4(accent1)} blank 1,1+1 #4472c4", translated[1])
}

// The id of a table's style is kept as far as an id can go, however many pieces
// it comes in.
func TestReadDMLNode_StyleID(t *testing.T) {
	const id = "{5C22544A-7EE6-4342-B048-85BDC9FD1C3A}"
	read := func(inside string) string {
		n, _ := parseDMLNode([]byte(`<tblPr><tableStyleId>` + inside + `</tableStyleId></tblPr>`))
		require.NotNil(t, n)
		return n.child("tableStyleId").string()
	}
	assert.Equal(t, id, read(id))
	assert.Equal(t, id, read(id[:5]+"<!-- a -->"+id[5:9]+"<![CDATA["+id[9:]+"]]>"))
	assert.Len(t, read(strings.Repeat("0<!---->", 1000)), longestStyleID)
}
