package openxml

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// The parts a slide, a sheet or a document draws, small enough to read: a chart
// with a title and cached names, a SmartArt graphic of two boxes with its finished
// drawing, and the shapes on a sheet.
const (
	drawnNS = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`

	drawnChart = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
		`<c:chartSpace xmlns:c="http://schemas.openxmlformats.org/drawingml/2006/chart" ` + drawnNS + `><c:chart>` +
		`<c:title><c:tx><c:rich><a:bodyPr/><a:p><a:pPr><a:defRPr sz="1400"/></a:pPr><a:r><a:rPr lang="en-US" b="1"/><a:t>Sales by region</a:t></a:r></a:p></c:rich></c:tx></c:title>` +
		`<c:plotArea><c:barChart><c:ser><c:tx><c:strRef><c:f>Sheet1!$B$1</c:f><c:strCache><c:pt idx="0"><c:v>Revenue</c:v></c:pt></c:strCache></c:strRef></c:tx></c:ser></c:barChart></c:plotArea>` +
		`</c:chart><c:txPr><a:bodyPr/><a:p><a:pPr><a:defRPr/></a:pPr><a:endParaRPr lang="en-US"/></a:p></c:txPr></c:chartSpace>`

	drawnChartShapes = `<c:userShapes xmlns:c="http://schemas.openxmlformats.org/drawingml/2006/chart" ` + drawnNS + ` xmlns:cdr="http://schemas.openxmlformats.org/drawingml/2006/chartDrawing">` +
		`<cdr:relSizeAnchor><cdr:sp><cdr:nvSpPr><cdr:cNvPr id="2" name="Note"/></cdr:nvSpPr><cdr:txBody><a:bodyPr/><a:p><a:r><a:t>Best year</a:t></a:r></a:p></cdr:txBody></cdr:sp></cdr:relSizeAnchor></c:userShapes>`

	drawnData = `<dgm:dataModel xmlns:dgm="http://schemas.openxmlformats.org/drawingml/2006/diagram" ` + drawnNS + `><dgm:ptLst>` +
		`<dgm:pt modelId="{A}"><dgm:prSet/><dgm:t><a:bodyPr/><a:p><a:r><a:rPr lang="en-US" dirty="0"/><a:t>Plan</a:t></a:r></a:p></dgm:t></dgm:pt>` +
		`<dgm:pt modelId="{B}"><dgm:prSet/><dgm:t><a:bodyPr/><a:p><a:r><a:rPr lang="en-US"/><a:t>Plan </a:t></a:r><a:r><a:rPr lang="en-US" b="1"/><a:t>again</a:t></a:r><a:br><a:rPr lang="en-US"/></a:br><a:r><a:rPr lang="en-US"/><a:t>later</a:t></a:r><a:endParaRPr lang="en-US"/></a:p></dgm:t></dgm:pt>` +
		`<dgm:pt modelId="{S}" type="sibTrans"><dgm:t><a:bodyPr/><a:p><a:endParaRPr lang="en-US"/></a:p></dgm:t></dgm:pt>` +
		`<dgm:pt modelId="{BOX1}" type="pres"/><dgm:pt modelId="{BOX2}" type="pres"/></dgm:ptLst><dgm:cxnLst>` +
		`<dgm:cxn modelId="{1}" type="presOf" srcId="{B}" destId="{BOX1}" srcOrd="0" destOrd="1"/>` +
		`<dgm:cxn modelId="{2}" type="presOf" srcId="{A}" destId="{BOX1}" srcOrd="0" destOrd="0"/>` +
		`<dgm:cxn modelId="{3}" type="presOf" srcId="{A}" destId="{BOX2}" srcOrd="1" destOrd="0"/></dgm:cxnLst>` +
		`<dgm:extLst><a:ext uri="u"><dsp:dataModelExt xmlns:dsp="http://schemas.microsoft.com/office/drawing/2008/diagram" relId="rIdDrawing" minVer="1"/></a:ext></dgm:extLst></dgm:dataModel>`

	drawnPlanBox1 = `<a:p><a:pPr lvl="0" defTabSz="1000"/><a:r><a:rPr lang="en-US" sz="2400" kern="1200" dirty="0"/><a:t>Plan</a:t></a:r></a:p>`
	drawnPlanBox2 = `<a:p><a:pPr algn="ctr"/><a:r><a:rPr lang="en-US" sz="3600" kern="1200" dirty="0"/><a:t>Plan</a:t></a:r></a:p>`
	drawnAgain    = `<a:p><a:pPr lvl="1"/><a:r><a:rPr lang="en-US" sz="1800" kern="1200"/><a:t>Plan </a:t></a:r><a:r><a:rPr lang="en-US" sz="1800" b="1" kern="1200"/><a:t>again</a:t></a:r><a:br><a:rPr lang="en-US" sz="1800" kern="1200"/></a:br><a:r><a:rPr lang="en-US" sz="1800" kern="1200"/><a:t>later</a:t></a:r><a:endParaRPr lang="en-US" sz="1800" kern="1200"/></a:p>`

	drawnDrawing = `<dsp:drawing xmlns:dgm="http://schemas.openxmlformats.org/drawingml/2006/diagram" xmlns:dsp="http://schemas.microsoft.com/office/drawing/2008/diagram" ` + drawnNS + `><dsp:spTree>` +
		`<dsp:sp modelId="{BOX1}"><dsp:style/><dsp:txBody><a:bodyPr/><a:lstStyle/>` + drawnPlanBox1 + drawnAgain + `</dsp:txBody></dsp:sp>` +
		`<dsp:sp modelId="{ARROW}"><dsp:txBody><a:bodyPr/><a:p><a:endParaRPr lang="en-US" sz="900"/></a:p></dsp:txBody></dsp:sp>` +
		`<dsp:sp modelId="{BOX2}"><dsp:txBody><a:bodyPr/>` + drawnPlanBox2 + `</dsp:txBody></dsp:sp></dsp:spTree></dsp:drawing>`

	drawnSheetShapes = `<xdr:wsDr xmlns:xdr="http://schemas.openxmlformats.org/drawingml/2006/spreadsheetDrawing" ` + drawnNS + ` xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006">` +
		`<xdr:twoCellAnchor><xdr:sp macro="" textlink=""><xdr:nvSpPr><xdr:cNvPr id="2" name="TextBox 1" descr="A yellow note"/></xdr:nvSpPr><xdr:txBody><a:bodyPr/><a:p><a:r><a:rPr lang="en-US" sz="1100"/><a:t>Check these numbers</a:t></a:r></a:p></xdr:txBody></xdr:sp></xdr:twoCellAnchor>` +
		`<xdr:twoCellAnchor><xdr:sp macro="" textlink="Sheet1!$A$1"><xdr:nvSpPr><xdr:cNvPr id="3" name="Linked"/></xdr:nvSpPr><xdr:txBody><a:bodyPr/><a:p><a:fld id="{F}" type="TxLink"><a:t>From a cell</a:t></a:fld></a:p></xdr:txBody></xdr:sp></xdr:twoCellAnchor>` +
		`<mc:AlternateContent><mc:Choice Requires="a14"><xdr:sp macro="" textlink=""><xdr:nvSpPr><xdr:cNvPr id="5" name="Formula"/></xdr:nvSpPr><xdr:txBody><a:bodyPr/><a:p><a14:m xmlns:a14="http://schemas.microsoft.com/office/drawing/2010/main"><m:oMath xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math"><m:r><m:t>a+b</m:t></m:r></m:oMath></a14:m></a:p></xdr:txBody></xdr:sp></mc:Choice><mc:Fallback><xdr:sp macro="" textlink=""><xdr:txBody><a:bodyPr/><a:p><a:r><a:t>a+b</a:t></a:r></a:p></xdr:txBody></xdr:sp></mc:Fallback></mc:AlternateContent>` +
		`<mc:AlternateContent><mc:Choice Requires="sle15"/><mc:Fallback><xdr:sp macro="" textlink=""><xdr:nvSpPr><xdr:cNvPr id="4" name="Slicer"/></xdr:nvSpPr><xdr:txBody><a:bodyPr/><a:p><a:r><a:t>This shape represents a slicer.</a:t></a:r></a:p></xdr:txBody></xdr:sp></mc:Fallback></mc:AlternateContent>` +
		`</xdr:wsDr>`

	drawnPicture = `<xdr:wsDr xmlns:xdr="http://schemas.openxmlformats.org/drawingml/2006/spreadsheetDrawing" ` + drawnNS + `/>`
)

// drawnRels is a part's relationships, given as id, type and target.
func drawnRels(rels ...[3]string) string {
	var b strings.Builder
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for _, r := range rels {
		b.WriteString(`<Relationship Id="` + r[0] + `" Type="` + r[1] + `" Target="` + r[2] + `"/>`)
	}
	return b.String() + `</Relationships>`
}

func drawnTypes(main, contentType string) string {
	return `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/` + main + `" ContentType="` + contentType + `"/></Types>`
}

// drawnDeck is a deck of two slides. The first draws the chart and the SmartArt
// graphic, whose parts stand at names no producer writes: the relationship states
// what a part is. The second slide is hidden and draws a chart.
func drawnDeck(t *testing.T) []byte {
	slide := func(attr, text string) string {
		return `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" ` + drawnNS + attr + `><p:cSld><p:spTree><p:sp><p:nvSpPr><p:cNvPr id="2" name="T"/></p:nvSpPr><p:txBody><a:bodyPr/><a:p><a:r><a:t>` + text + `</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`
	}
	return zipBytes(t, [][2]string{
		{"[Content_Types].xml", drawnTypes("ppt/presentation.xml", ctPresentDoc+".presentation.main+xml")},
		{"_rels/.rels", drawnRels([3]string{"rId1", relTypeMainDoc, "ppt/presentation.xml"})},
		{"ppt/presentation.xml", `<p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" ` + drawnNS + `><p:sldIdLst><p:sldId id="256" r:id="rId1"/><p:sldId id="257" r:id="rId2"/></p:sldIdLst></p:presentation>`},
		{"ppt/_rels/presentation.xml.rels", drawnRels([3]string{"rId1", relTypeSlide, "slides/slide1.xml"}, [3]string{"rId2", relTypeSlide, "slides/slide2.xml"})},
		{"ppt/slides/slide1.xml", slide("", "First slide")},
		{"ppt/slides/_rels/slide1.xml.rels", drawnRels(
			[3]string{"rId1", relTypeDiagramData, "../smart/words.xml"},
			[3]string{"rId2", relTypeChart, "../graphs/one.xml"},
			[3]string{"rId3", relTypeNotesSlide, "../notesSlides/notesSlide1.xml"},
			[3]string{"rIdDrawing", relTypeDiagramDrawing, "../smart/finished.xml"})},
		{"ppt/slides/slide2.xml", slide(` show="0"`, "Second slide")},
		{"ppt/slides/_rels/slide2.xml.rels", drawnRels([3]string{"rId1", relTypeChart, "../graphs/two.xml"})},
		{"ppt/notesSlides/notesSlide1.xml", strings.ReplaceAll(slide("", "A note"), "p:sld", "p:notes")},
		{"ppt/graphs/one.xml", drawnChart},
		{"ppt/graphs/_rels/one.xml.rels", drawnRels([3]string{"rId1", relTypeChartShapes, "../drawings/drawing1.xml"})},
		{"ppt/graphs/two.xml", strings.ReplaceAll(drawnChart, "Sales by region", "Hidden sales")},
		{"ppt/drawings/drawing1.xml", drawnChartShapes},
		{"ppt/smart/words.xml", drawnData},
		{"ppt/smart/finished.xml", drawnDrawing},
	})
}

// drawnWorkbook is a workbook of a sheet with shapes and a chart, a chart sheet
// and a hidden sheet with a chart.
func drawnWorkbook(t *testing.T) []byte {
	const sml = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` + drawnNS
	sheet := `<worksheet ` + sml + `><sheetData/><drawing r:id="rId1"/></worksheet>`
	return zipBytes(t, [][2]string{
		{"[Content_Types].xml", drawnTypes("xl/workbook.xml", ctSpreadDoc+".sheet.main+xml")},
		{"_rels/.rels", drawnRels([3]string{"rId1", relTypeMainDoc, "xl/workbook.xml"})},
		{"xl/workbook.xml", `<workbook ` + sml + `><sheets><sheet name="Graph" sheetId="2" r:id="rId2"/><sheet name="Data" sheetId="1" r:id="rId1"/><sheet name="Old" sheetId="3" state="hidden" r:id="rId3"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", drawnRels(
			[3]string{"rId1", relTypeWorksheet, "worksheets/sheet1.xml"},
			[3]string{"rId2", relTypeChartSheet, "chartsheets/sheet1.xml"},
			[3]string{"rId3", relTypeWorksheet, "worksheets/sheet2.xml"})},
		{"xl/worksheets/sheet1.xml", sheet},
		{"xl/worksheets/_rels/sheet1.xml.rels", drawnRels([3]string{"rId1", relTypeDrawing, "../drawings/drawing1.xml"})},
		{"xl/worksheets/sheet2.xml", sheet},
		{"xl/worksheets/_rels/sheet2.xml.rels", drawnRels([3]string{"rId1", relTypeDrawing, "../drawings/drawing3.xml"})},
		{"xl/chartsheets/sheet1.xml", `<chartsheet ` + sml + `><drawing r:id="rId1"/></chartsheet>`},
		{"xl/chartsheets/_rels/sheet1.xml.rels", drawnRels([3]string{"rId1", relTypeDrawing, "../drawings/drawing2.xml"})},
		{"xl/drawings/drawing1.xml", drawnSheetShapes},
		{"xl/drawings/_rels/drawing1.xml.rels", drawnRels(
			[3]string{"rId1", relTypeChart, "../charts/chart1.xml"},
			[3]string{"rId2", relTypeDiagramData, "../diagrams/data1.xml"},
			[3]string{"rIdDrawing", relTypeDiagramDrawing, "../diagrams/drawing1.xml"})},
		{"xl/drawings/drawing2.xml", drawnPicture},
		{"xl/drawings/_rels/drawing2.xml.rels", drawnRels([3]string{"rId1", relTypeChart, "../charts/chart2.xml"})},
		{"xl/drawings/drawing3.xml", drawnPicture},
		{"xl/drawings/_rels/drawing3.xml.rels", drawnRels([3]string{"rId1", relTypeChart, "../charts/chart3.xml"})},
		{"xl/charts/chart1.xml", drawnChart},
		{"xl/charts/chart2.xml", strings.ReplaceAll(drawnChart, "Sales by region", "Sales by year")},
		{"xl/charts/chart3.xml", strings.ReplaceAll(drawnChart, "Sales by region", "Old sales")},
		{"xl/diagrams/data1.xml", drawnData},
		{"xl/diagrams/drawing1.xml", drawnDrawing},
	})
}

func drawnTexts(blocks []*model.Block) []string {
	var out []string
	for _, b := range blocks {
		text := strings.ReplaceAll(b.SourceText(), "\n", "/")
		if v, ok := b.Structure(); ok && v != nil && v.Visibility == model.VisibilityHidden {
			text += " (hidden)"
		}
		out = append(out, text)
	}
	return out
}

func TestDrawnText_IsRead(t *testing.T) {
	deck, book := drawnDeck(t), drawnWorkbook(t)
	set := func(values map[string]any) func(*Config) {
		return func(c *Config) { require.NoError(t, c.ApplyMap(values)) }
	}
	for _, c := range []struct {
		name string
		data []byte
		uri  string
		cfg  func(*Config)
		want []string
	}{
		{"deck", deck, "a.pptx", nil, []string{"First slide", "Sales by region", "Best year", "Plan", "Plan againlater", "A note"}},
		{"deck with its hidden slide", deck, "a.pptx", set(map[string]any{"translate_hidden_slides": true}), []string{"First slide", "Sales by region", "Best year", "Plan", "Plan againlater", "A note", "Second slide (hidden)", "Hidden sales (hidden)"}},
		{"deck without charts", deck, "a.pptx", set(map[string]any{"translate_charts": false}), []string{"First slide", "Plan", "Plan againlater", "A note"}},
		{"deck without SmartArt", deck, "a.pptx", set(map[string]any{"translate_diagrams": false}), []string{"First slide", "Sales by region", "Best year", "A note"}},
		{"workbook", book, "a.xlsx", nil, []string{"Data", "Old (hidden)", "Sales by year", "Check these numbers", "Sales by region", "Plan", "Plan againlater", "Old sales (hidden)"}},
		{"workbook without shapes", book, "a.xlsx", set(map[string]any{"translate_shapes": false}), []string{"Data", "Old (hidden)", "Sales by year", "Sales by region", "Plan", "Plan againlater", "Old sales (hidden)"}},
		{"workbook read whole", book, "a.xlsx", set(map[string]any{"extract_non_translatable_content": true}), []string{"Data", "Old (hidden)", "Sales by year", "Check these numbers", "Sales by region", "Plan", "Plan againlater", "Old sales (hidden)"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, drawnTexts(readBlocksWith(t, c.data, c.uri, c.cfg)))
			assertSamePackageBytes(t, c.data, roundtripWithConfig(t, c.data, c.uri, func(cfg *Config) {
				if c.cfg != nil {
					c.cfg(cfg)
				}
			}))
		})
	}
}

// A translation of a chart, of a graphic and of a shape changes their text alone,
// and the finished drawing of the graphic shows the new words in the size and with
// the breaks it had.
func TestDrawnText_IsWritten(t *testing.T) {
	words := map[string]string{
		"Sales by region": "Salg etter region", "Best year": "Beste år", "Check these numbers": "Sjekk disse tallene",
		"Plan": "Planlegg",
	}
	deckDrawing := strings.NewReplacer(
		drawnPlanBox1, strings.Replace(drawnPlanBox1, ">Plan<", ">Planlegg<", 1),
		drawnPlanBox2, strings.Replace(drawnPlanBox2, ">Plan<", ">Planlegg<", 1),
	).Replace(drawnDrawing)
	for _, c := range []struct {
		uri   string
		data  []byte
		parts map[string]string
	}{
		{"a.pptx", drawnDeck(t), map[string]string{
			"ppt/graphs/one.xml":        strings.Replace(drawnChart, "Sales by region", "Salg etter region", 1),
			"ppt/drawings/drawing1.xml": strings.Replace(drawnChartShapes, "Best year", "Beste år", 1),
			"ppt/smart/words.xml":       strings.Replace(drawnData, ">Plan<", ">Planlegg<", 1),
			"ppt/smart/finished.xml":    deckDrawing,
		}},
		{"a.xlsx", drawnWorkbook(t), map[string]string{
			"xl/charts/chart1.xml":     strings.Replace(drawnChart, "Sales by region", "Salg etter region", 1),
			"xl/drawings/drawing1.xml": strings.Replace(drawnSheetShapes, "Check these numbers", "Sjekk disse tallene", 1),
			"xl/diagrams/data1.xml":    strings.Replace(drawnData, ">Plan<", ">Planlegg<", 1),
			"xl/diagrams/drawing1.xml": deckDrawing,
		}},
	} {
		t.Run(c.uri, func(t *testing.T) {
			change := func(b *model.Block) []model.Run {
				to, ok := words[b.SourceText()]
				if !ok {
					return nil
				}
				runs := model.CloneRuns(b.SourceRuns())
				for i := range runs {
					if runs[i].Text != nil {
						runs[i].Text = &model.TextRun{Text: to}
					}
				}
				return runs
			}
			translated := writeBackWithTargets(t, c.data, c.uri, change)
			edited := editSourceInPlace(t, c.data, c.uri, func(b *model.Block) {
				if runs := change(b); runs != nil {
					b.EditSourceRuns(runs)
				}
			})
			for name, before := range zipEntries(t, c.data) {
				want, ok := c.parts[name]
				if !ok {
					want = string(before)
				}
				assert.Equal(t, want, string(zipPart(t, translated, name)), "translation: %s", name)
				assert.Equal(t, want, string(zipPart(t, edited, name)), "edit: %s", name)
			}
		})
	}
}

// updateDiagramDrawing puts the text of the data into the runs of the drawing.
func TestUpdateDiagramDrawing(t *testing.T) {
	data := func(from, to string) string {
		require.Contains(t, drawnData, from)
		return strings.Replace(drawnData, from, to, 1)
	}
	drawing := func(from, to string) string {
		require.Contains(t, drawnDrawing, from)
		return strings.Replace(drawnDrawing, from, to, 1)
	}
	const (
		again     = `<a:r><a:rPr lang="en-US" b="1"/><a:t>again</a:t></a:r>`
		drawAgain = `<a:r><a:rPr lang="en-US" sz="1800" b="1" kern="1200"/><a:t>again</a:t></a:r>`
	)
	for _, c := range []struct{ name, after, want string }{
		{"no change", drawnData, drawnDrawing},
		{"a form of the same text", data(`<dgm:t><a:bodyPr/><a:p><a:r>`, `<dgm:t><a:bodyPr></a:bodyPr><a:p ><a:r >`), drawnDrawing},
		{"one run of several", data("again", "once more"), drawing("again", "once more")},
		{"a run that is gone", data(again, ``), drawing(drawAgain, ``)},
		{"a run no longer bold", data(again, strings.Replace(again, ` b="1"`, ``, 1)), drawing(drawAgain, strings.Replace(drawAgain, ` b="1"`, ``, 1))},
		{"a new run in italics", data(again, again+`<a:r><a:rPr lang="en-US" i="1"/><a:t> soon</a:t></a:r>`), drawing(drawAgain, drawAgain+`<a:r><a:rPr lang="en-US" sz="1800" kern="1200" i="1"/><a:t> soon</a:t></a:r>`)},
		{"a break that is gone", data(`<a:br><a:rPr lang="en-US"/></a:br>`, ``), drawing(`<a:br><a:rPr lang="en-US" sz="1800" kern="1200"/></a:br>`, ``)},
		{"a character the markup reserves", data("again", "&lt;R&amp;D&gt;"), drawing("again", "&lt;R&amp;D&gt;")},
		{"another number of paragraphs", data(`</dgm:t></dgm:pt><dgm:pt modelId="{B}">`, `<a:p><a:r><a:t>x</a:t></a:r></a:p></dgm:t></dgm:pt><dgm:pt modelId="{B}">`), drawnDrawing},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := updateDiagramDrawing([]byte(drawnData), []byte(c.after), []byte(drawnDrawing))
			require.NoError(t, err)
			assert.Equal(t, c.want, string(got))
		})
	}
}

// Public files with a chart, SmartArt or shapes, and the first texts in them. The
// parts are read in the three formats alike.
func TestDrawnText_PublicFiles(t *testing.T) {
	dir := testdataDir(t)
	for name, want := range map[string][]string{
		"diagrams.pptx":                  {"STATEMENT", "This is the statement."},
		"include-slides-w-chart.pptx":    {"Chart title"},
		"include-slides-w-smartart.pptx": {"Smart", "Art", "Foo", "Bar", "Baz"},
		"smartart.xlsx":                  {"Ich", "bin", "ein", "Smart", "Art"},
		"textfield.xlsx":                 {"Ich bin ein Textfeld!"},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, b := range readBlocksWith(t, readBytes(t, filepath.Join(dir, name)), name, nil) {
				if part := b.Properties["partPath"]; !strings.Contains(part, "/slides/") && !strings.HasPrefix(part, "docProps/") && !strings.Contains(part, "sheet") && !strings.Contains(part, "sharedStrings") {
					got = append(got, b.SourceText())
				}
			}
			assert.Equal(t, want, got)
		})
	}
}
