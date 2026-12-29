package openxml

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// Relationship types of the parts that hold what a page, a slide or a sheet
// draws. The Microsoft types have one form in Transitional and Strict packages.
const (
	relTypeChartSheet = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/chartsheet"
	// relTypeChartShapes names the shapes drawn on a chart.
	relTypeChartShapes = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/chartUserShapes"
	// relTypeChartEx names a chart of the kinds added in Office 2016, such as a
	// waterfall or a treemap ([MS-ODRAWXML]).
	relTypeChartEx = "http://schemas.microsoft.com/office/2014/relationships/chartEx"
	// relTypeDiagramDrawing names the finished drawing of a SmartArt graphic
	// ([MS-ODRAWXML]). See diagram_drawing.go.
	relTypeDiagramDrawing = "http://schemas.microsoft.com/office/2007/relationships/diagramDrawing"
)

// isDrawnText reports whether a relationship of this type names a DrawingML part
// the reader takes text from beside the main parts: a chart, the shapes on a
// chart, the data of a SmartArt graphic, or the drawing of a sheet.
func isDrawnText(relType string) bool {
	switch relType {
	case relTypeChart, relTypeChartEx, relTypeChartShapes, relTypeDiagramData, relTypeDrawing:
		return true
	}
	return false
}

// drawnParts returns the parts that hold the text a slide, a layout, a master or
// a sheet draws beside its own: the drawing of a sheet, then the charts, each
// with the shapes on it, then the SmartArt graphics. Settings can leave each
// kind out; with a nil cfg all are returned.
func (info *containerInfo) drawnParts(part string, cfg *Config) []string {
	all := cfg == nil
	var parts, charts, diagrams []string
	for _, rel := range info.relationships[partRelsPath(part)] {
		if rel.Part == "" {
			continue
		}
		switch rel.Type {
		case relTypeDrawing:
			if all || cfg.TranslateShapes {
				parts = append(parts, rel.Part)
			}
			parts = append(parts, info.drawnParts(rel.Part, cfg)...)
		case relTypeChart, relTypeChartEx:
			if all || cfg.TranslateCharts {
				charts = append(charts, rel.Part)
			}
		case relTypeDiagramData:
			if all || cfg.TranslateDiagrams {
				diagrams = append(diagrams, rel.Part)
			}
		}
	}
	slices.SortFunc(charts, naturalCompare)
	slices.SortFunc(diagrams, naturalCompare)
	for _, chart := range charts {
		parts = append(parts, chart)
		if shapes := info.related(chart, relTypeChartShapes); shapes != "" {
			parts = append(parts, shapes)
		}
	}
	return append(parts, diagrams...)
}

// hiddenSheetDrawings returns the parts the hidden sheets of a workbook draw, or
// nil.
func hiddenSheetDrawings(info *containerInfo) map[string]bool {
	var out map[string]bool
	for sheet := range info.hiddenSheets {
		for _, part := range info.drawnParts(sheet, nil) {
			if out == nil {
				out = make(map[string]bool)
			}
			out[part] = true
		}
	}
	return out
}

// parseDrawnPart reads a part isDrawnText accepts. The shapes on a sheet or on a
// chart keep their paragraphs in a text body, as the shapes on a slide do. A
// chart and a SmartArt graphic keep them in elements of their own.
func (p *dmlParser) parseDrawnPart(data []byte, partPath, relType string, emitBlock func(*model.Block)) error {
	switch relType {
	case relTypeDrawing, relTypeChartShapes:
		p.drawing = true
		return p.parsePart(data, partPath, emitBlock)
	}
	return p.parseChartOrDiagramPart(data, partPath, emitBlock)
}

// isStructurallyEmptyDMLBlockProperties reports whether a captured
// DrawingML block-properties container (e.g. <a:pPr>...</a:pPr>) carries
// no attributes on the outer element AND only structurally-empty child
// run-property containers (<a:defRPr/>, <a:defRPr></a:defRPr>). Mirrors
// okapi's BlockProperties.Default.isEmpty (line 203-205 of okapi/
// filters/openxml/src/main/java/net/sf/okapi/filters/openxml/
// BlockProperties.java) in combination with RunProperties.Default.
// getEvents (line 580 of RunProperties.java), which together drop both
// the inner empty defRPr and the outer pPr from the round-trip output.
//
// The simple_chart fixture's chart-title paragraph
// <a:p><a:pPr><a:defRPr/></a:pPr><a:r>...</a:r></a:p> demonstrates the
// pattern: gold/Transimple_chart.docx emits just <a:p><a:r>...</a:r></a:p>.
//
// The check decodes rather than matching text, so the source's choice of
// empty-element form and quote character does not decide the answer: a capture
// replays the bytes it was written with.
func isStructurallyEmptyDMLBlockProperties(raw string) bool {
	d := newRawDecoderString(raw)
	depth := 0
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return true
		}
		if err != nil {
			return false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch depth {
			case 1:
				// The container itself: any attribute makes it meaningful.
				if t.Name.Local != "pPr" || len(t.Attr) > 0 {
					return false
				}
			case 2:
				// Only an attribute-free <a:defRPr> is scaffolding.
				if t.Name.Local != "defRPr" || len(t.Attr) > 0 {
					return false
				}
			default:
				return false
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return false
			}
		case xml.Comment:
			return false
		}
	}
}

// Chart and diagram parts in DOCX/PPTX/XLSX use the DrawingML
// chart/diagram schema (ECMA-376-1 §21.2 charts, §21.4 diagrams). Their
// translatable text lives inside DrawingML <a:p> paragraphs which are
// NOT wrapped in <txBody> — chart titles use
//
//	<c:title><c:tx><c:rich><a:p>...</a:p></c:rich></c:tx></c:title>
//
// per ECMA-376-1 §21.2.2.210 (Tx) / §21.2.2.156 (Rich), and SmartArt
// diagram nodes use
//
//	<dgm:pt><dgm:t><a:p>...</a:p></dgm:t></dgm:pt>
//
// per ECMA-376-1 §21.4.5.10 (Pt) / §21.4.5.16 (T). The names of the
// categories and series inside <c:strCache><c:pt><c:v>...</c:v> repeat
// cells of the workbook the chart draws. A name changed in one of the two
// places alone is replaced or lost when a person opens the data of the
// chart, so both are left alone, as Okapi does by default. See
// gold/Transimple_chart.docx where only "Widget Sales" (the <c:rich><a:p>
// title) is translated; cached "1st Qtr" etc. are passed through.
//
// Upstream parity: Okapi routes both content types through
// StyledTextPart with an empty ChartFragments wrapper:
//
//	WordDocument.java line 202-203 (Drawing.DIAGRAM_DATA_TYPE,
//	  Drawing.CHART_TYPE → isStyledTextPart)
//	WordDocument.java line 244-252 (StyledTextPart constructor)
//	StyledTextPart.java line 49-100 (paragraph processing)
//
// StyledTextPart processes the entire stream as DrawingML, walking
// <a:p>/<a:r>/<a:t> exactly the same way it walks WordprocessingML
// inside word/document.xml. Empty paragraphs (those containing only
// <a:endParaRPr lang="..."/>) are kept as <a:p/> with the lang-
// stripping skippable elements applied.
//
// Implementation note: the dmlParser already handles <a:p> paragraphs
// correctly (parseParagraph reuses captureRawElement to drop
// endParaRPr inside paragraphs, mergeRuns/isEmptyRuns to identify
// text-bearing vs empty paragraphs). The chart/diagram dispatch just
// needs a freestanding-<a:p>-triggered top-level walk instead of the
// txBody-triggered one used for PPTX slides.

// parseChartOrDiagramPart processes a chart part or the data part of a
// SmartArt graphic. It walks the entire XML
// stream emitting most events to skeleton, but recognises freestanding
// <a:p> paragraphs (DrawingML-main namespace, local-name match) and
// runs them through the normal paragraph extractor. Other elements,
// including chart-namespace (<c:...>) and diagram-namespace (<dgm:...>)
// containers, plus chart-specific <c:strCache>/<c:numCache>/<c:txPr>
// blocks, pass through unchanged.
func (p *dmlParser) parseChartOrDiagramPart(data []byte, partPath string, emitBlock func(*model.Block)) error {
	p.path.ensurePart(partPath)
	d := newRawDecoder(data)

	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("dml: parsing %s: %w", partPath, err)
		}

		switch t := tok.(type) {
		case xml.StartElement:
			// <a:p> at any depth is a translatable paragraph (chart
			// rich-text title, chart axis label, diagram node text,
			// diagram font defaults inside <c:txPr>). Namespace match
			// on the prefix-resolved URI ensures we don't misfire on
			// homonyms (e.g. <c:p> would be in the chart namespace).
			if t.Name.Local == "p" && isDMLNamespace(t.Name.Space) {
				if err := p.parseParagraph(d, partPath, emitBlock); err != nil {
					return err
				}
				continue
			}
			p.skelWriteStartElement(d, t)

		case xml.EndElement:
			p.skelWriteEndElement(d)

		case xml.CharData:
			p.skelRaw(d)

		case xml.ProcInst:
			p.skelRaw(d)

		case xml.Comment:
			p.skelRaw(d)
		}
	}
	return nil
}
