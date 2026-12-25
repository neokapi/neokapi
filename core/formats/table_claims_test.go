package formats_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/asciidoc"
	"github.com/neokapi/neokapi/core/formats/csv"
	"github.com/neokapi/neokapi/core/formats/doclang"
	"github.com/neokapi/neokapi/core/formats/docling"
	"github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/formats/markdown"
	"github.com/neokapi/neokapi/core/formats/openxml"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
	"github.com/neokapi/neokapi/core/structure"
)

// A document can claim any number for the size of a table and for the place and
// the reach of a cell. These tables claim what no table has, and go through every
// format that has tables, both ways. A reader or writer that is added joins them
// in tableFiles and tableWriters.
//
// A cell a document can ask for is cheap to write and can be dear to read, so
// what is measured is how the work grows: four times the cells may cost about
// four times as much. It is counted in allocations and in what is written,
// because a time depends on the machine. The loops that allocate nothing are
// counted where they are (model.MergedCells, projection.layOut).

// claimedCell is a cell with the text "x", and what the file says of it.
type claimedCell struct {
	// before is how many columns of the row it leaves out before the cell.
	before        int
	columns, rows int
}

const (
	huge     = 999_999_999
	tooLong  = math.MaxInt // written with more digits than a number has
	mostReal = 40          // what a format is given that has no way to claim a number
)

var claimedTables = []struct {
	name string
	// columns is how many the table says it has.
	columns int
	rows    func(cells int) [][]claimedCell
}{
	{"every cell covers everything", 3, func(n int) [][]claimedCell {
		return inRows(n, 1, func(int) claimedCell { return claimedCell{columns: huge, rows: huge} })
	}},
	{"every cell of long rows covers everything", 1000, func(n int) [][]claimedCell {
		return inRows(n, 500, func(int) claimedCell { return claimedCell{columns: huge, rows: huge} })
	}},
	{"every cell covers every row", 1000, func(n int) [][]claimedCell {
		return inRows(n, 4, func(int) claimedCell { return claimedCell{columns: 1, rows: huge} })
	}},
	{"every cell covers half a line", model.MaxTableColumns, func(n int) [][]claimedCell {
		return inRows(n, 2, func(int) claimedCell { return claimedCell{columns: model.MaxTableColumns / 2, rows: 9999} })
	}},
	{"a billion columns", huge, func(n int) [][]claimedCell {
		return inRows(n, 1, func(int) claimedCell { return claimedCell{columns: 1, rows: 1} })
	}},
	{"numbers too long to read", tooLong, func(n int) [][]claimedCell {
		return inRows(n, 2, func(int) claimedCell { return claimedCell{columns: tooLong, rows: tooLong} })
	}},
	{"a billion columns before every cell", 3, func(n int) [][]claimedCell {
		return inRows(n, 1, func(int) claimedCell { return claimedCell{before: huge, columns: 1, rows: 1} })
	}},
	{"cells scattered over the largest table", model.MaxTableColumns, func(n int) [][]claimedCell {
		return inRows(n, 1, func(i int) claimedCell {
			return claimedCell{before: i * 7919 % model.MaxTableColumns, columns: 1, rows: 1}
		})
	}},
	{"a cell at the end of the largest row", model.MaxTableColumns, func(n int) [][]claimedCell {
		return inRows(n, 1, func(int) claimedCell { return claimedCell{before: model.MaxTableColumns - 1, columns: 1, rows: 1} })
	}},
	{"one cell and many empty rows", model.MaxTableColumns, func(n int) [][]claimedCell {
		return append(inRows(1, 1, func(int) claimedCell { return claimedCell{columns: huge, rows: huge} }), make([][]claimedCell, n-1)...)
	}},
	{"a wide row and then many empty rows", model.MaxTableColumns, func(n int) [][]claimedCell {
		return append(inRows(n/2, n/2, func(int) claimedCell { return claimedCell{columns: 1, rows: 1} }), make([][]claimedCell, n/2)...)
	}},
	{"a long row that covers everything and then many empty rows", 0, func(n int) [][]claimedCell {
		return append(inRows(n/2, n/2, func(int) claimedCell { return claimedCell{columns: huge, rows: huge} }), make([][]claimedCell, n/2)...)
	}},
	{"numbers below one", -5, func(n int) [][]claimedCell {
		return inRows(n, 2, func(int) claimedCell { return claimedCell{before: -huge, columns: -huge, rows: -huge} })
	}},
}

func inRows(cells, perRow int, cell func(i int) claimedCell) [][]claimedCell {
	rows := make([][]claimedCell, (cells+perRow-1)/perRow)
	for i := range cells {
		rows[i/perRow] = append(rows[i/perRow], cell(i))
	}
	return rows
}

func texts(rows [][]claimedCell) int {
	n := 0
	for _, row := range rows {
		n += len(row)
	}
	return n
}

func digits(n int) string {
	if n == tooLong {
		return strings.Repeat("9", 30)
	}
	return strconv.Itoa(n)
}

func zipOf(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		require.NoError(t, err)
		_, err = io.WriteString(w, content)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.String()
}

func officeFile(t *testing.T, main, contentType, content string, more map[string]string) string {
	t.Helper()
	const pkg = "http://schemas.openxmlformats.org/package/2006/"
	files := map[string]string{
		"[Content_Types].xml": `<Types xmlns="` + pkg + `content-types"><Default Extension="xml" ContentType="application/xml"/>` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Override PartName="/` + main + `" ContentType="application/vnd.openxmlformats-officedocument.` + contentType + `.main+xml"/>` +
			`<Override PartName="/ppt/slides/slide1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/></Types>`,
		"_rels/.rels": `<Relationships xmlns="` + pkg + `relationships"><Relationship Id="rId1" ` +
			`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="` + main + `"/></Relationships>`,
		main: content,
	}
	maps.Copy(files, more)
	return zipOf(t, files)
}

// tableFiles write a crafted table the way each format says it, with a text
// before and after it.
var tableFiles = []struct {
	name   string
	reader func() format.DataFormatReader
	// tags is set for a reader that reads the file tag by tag to write it back.
	tags  bool
	write func(t *testing.T, columns int, rows [][]claimedCell) string
}{
	{"html", func() format.DataFormatReader { return html.NewReader() }, false, writeHTMLClaims},
	{"html, tag by tag", func() format.DataFormatReader { return html.NewReader() }, true, writeHTMLClaims},
	{"asciidoc", func() format.DataFormatReader { return asciidoc.NewReader() }, true, func(_ *testing.T, columns int, rows [][]claimedCell) string {
		var b strings.Builder
		fmt.Fprintf(&b, "Before.\n\n[cols=%s]\n|===\n", digits(max(columns, 0)))
		for _, row := range rows {
			for _, c := range row {
				if c.before > 0 {
					fmt.Fprintf(&b, "%s+|\n", digits(c.before))
				}
				fmt.Fprintf(&b, "%s.%s+|x\n", digits(max(c.columns, 0)), digits(max(c.rows, 0)))
			}
		}
		return b.String() + "|===\n\nAfter.\n"
	}},
	{"markdown", func() format.DataFormatReader { return markdown.NewReader() }, true, func(_ *testing.T, columns int, rows [][]claimedCell) string {
		// Every column of a Markdown table stands in the file.
		wide := min(max(columns, 1), 50)
		for _, row := range rows {
			at := 0
			for _, c := range row {
				at += min(max(c.before, 0), mostReal) + 1
			}
			wide = max(wide, at)
		}
		var b strings.Builder
		b.WriteString("Before.\n\n" + strings.Repeat("|", wide+1) + "\n|" + strings.Repeat("-|", wide) + "\n")
		for _, row := range rows {
			b.WriteString("|")
			for _, c := range row {
				b.WriteString(strings.Repeat("|", min(max(c.before, 0), mostReal)) + "x|")
			}
			b.WriteString("\n")
		}
		return b.String() + "\nAfter.\n"
	}},
	{"doclang", func() format.DataFormatReader { return doclang.NewReader() }, false, func(_ *testing.T, _ int, rows [][]claimedCell) string {
		// So does every column of a DocLang table, the covered ones too.
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><doclang><text>Before.</text><table>`)
		for _, row := range rows {
			for _, c := range row {
				b.WriteString(strings.Repeat("<ecel/>", min(max(c.before, 0), mostReal)) + "<fcel/>x" + strings.Repeat("<lcel/>", min(max(c.columns-1, 0), mostReal)))
			}
			b.WriteString("<nl/>")
		}
		return b.String() + `</table><text>After.</text></doclang>`
	}},
	{"docling", func() format.DataFormatReader { return docling.NewReader() }, false, func(t *testing.T, columns int, rows [][]claimedCell) string {
		cells := []map[string]any{}
		for r, row := range rows {
			at := 0
			for _, c := range row {
				at += c.before
				cells = append(cells, map[string]any{
					"text": "x", "start_row_offset_idx": r, "start_col_offset_idx": at, "col_span": c.columns, "row_span": c.rows,
				})
				at++
			}
		}
		text := func(n int, s string) map[string]any {
			return map[string]any{"self_ref": fmt.Sprintf("#/texts/%d", n), "label": "text", "text": s}
		}
		doc, err := json.Marshal(map[string]any{
			"schema_name": "DoclingDocument", "version": "1.0.0", "name": "a",
			"body":  map[string]any{"self_ref": "#/body", "children": []any{map[string]any{"$ref": "#/texts/0"}, map[string]any{"$ref": "#/tables/0"}, map[string]any{"$ref": "#/texts/1"}}},
			"texts": []any{text(0, "Before."), text(1, "After.")},
			"tables": []any{map[string]any{"self_ref": "#/tables/0", "label": "table", "data": map[string]any{
				"num_rows": huge, "num_cols": columns, "table_cells": cells,
			}}},
		})
		require.NoError(t, err)
		return string(doc)
	}},
	{"word", func() format.DataFormatReader { return openxml.NewReader() }, true, func(t *testing.T, _ int, rows [][]claimedCell) string {
		const p = `<w:p><w:r><w:t>%s</w:t></w:r></w:p>`
		var b strings.Builder
		b.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + fmt.Sprintf(p, "Before.") + `<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="1"/></w:tblGrid>`)
		for _, row := range rows {
			outside := claimedCell{before: huge, columns: huge}
			if len(row) > 0 {
				outside = row[0]
			}
			fmt.Fprintf(&b, `<w:tr><w:trPr><w:gridBefore w:val="%s"/><w:gridAfter w:val="%s"/></w:trPr>`, digits(max(outside.before, 0)), digits(max(outside.columns, 0)))
			for _, c := range row {
				fmt.Fprintf(&b, `<w:tc><w:tcPr><w:gridSpan w:val="%s"/><w:vMerge w:val="restart"/></w:tcPr>`+p+`</w:tc><w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p/></w:tc>`, digits(max(c.columns, 0)), "x")
			}
			b.WriteString(`</w:tr>`)
		}
		b.WriteString(`</w:tbl>` + fmt.Sprintf(p, "After.") + `</w:body></w:document>`)
		return officeFile(t, "word/document.xml", "wordprocessingml.document", b.String(), nil)
	}},
	{"powerpoint", func() format.DataFormatReader { return openxml.NewReader() }, true, func(t *testing.T, columns int, rows [][]claimedCell) string {
		const ns = ` xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`
		const text = `<a:txBody><a:bodyPr/><a:p><a:r><a:t>%s</a:t></a:r></a:p></a:txBody>`
		shape := func(s string) string {
			return `<p:sp><p:spPr/>` + strings.ReplaceAll(fmt.Sprintf(text, s), "a:txBody", "p:txBody") + `</p:sp>`
		}
		var b strings.Builder
		b.WriteString(`<p:sld` + ns + `><p:cSld><p:spTree>` + shape("Before.") + `<p:graphicFrame><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/table"><a:tbl><a:tblPr/><a:tblGrid>` +
			strings.Repeat(`<a:gridCol w="100"/>`, min(max(columns, 1), 1000)) + `</a:tblGrid>`)
		for _, row := range rows {
			b.WriteString(`<a:tr h="1">`)
			for _, c := range row {
				b.WriteString(strings.Repeat(`<a:tc/>`, min(max(c.before, 0), mostReal)))
				fmt.Fprintf(&b, `<a:tc gridSpan="%s" rowSpan="%s">`+text+`</a:tc>`, digits(c.columns), digits(c.rows), "x")
			}
			b.WriteString(`</a:tr>`)
		}
		b.WriteString(`</a:tbl></a:graphicData></a:graphic></p:graphicFrame>` + shape("After.") + `</p:spTree></p:cSld></p:sld>`)
		rels := `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`
		return officeFile(t, "ppt/presentation.xml", "presentationml.presentation", `<p:presentation`+ns+`/>`, map[string]string{
			"ppt/_rels/presentation.xml.rels": rels, "ppt/slides/slide1.xml": b.String(),
		})
	}},
	{"excel", func() format.DataFormatReader { return openxml.NewReader() }, true, func(t *testing.T, _ int, rows [][]claimedCell) string {
		var data, merges strings.Builder
		column := func(n int) string {
			s := ""
			for n = min(max(n, 0), model.MaxTableColumns-1) + 1; n > 0; n = (n - 1) / 26 {
				s = string(rune('A'+(n-1)%26)) + s
			}
			return s
		}
		for r, row := range rows {
			fmt.Fprintf(&data, `<row r="%d">`, r+1)
			at := 0
			for _, c := range row {
				at += max(c.before, 0)
				ref := column(at) + strconv.Itoa(r+1)
				fmt.Fprintf(&data, `<c r="%s" t="inlineStr"><is><t>x</t></is></c>`, ref)
				if c.columns > 1 || c.rows > 1 {
					fmt.Fprintf(&merges, `<mergeCell ref="%s:XFD1048576"/>`, ref)
				}
				at++
			}
			data.WriteString(`</row>`)
		}
		after := ""
		if merges.Len() > 0 {
			after = `<mergeCells>` + merges.String() + `</mergeCells>`
		}
		return string(testutil.BuildXLSX(t, testutil.XLSX{Sheets: []testutil.XLSXSheet{{Name: "Data", SheetData: data.String(), After: after}}}))
	}},
	{"csv", func() format.DataFormatReader { return csv.NewReader() }, true, func(_ *testing.T, columns int, rows [][]claimedCell) string {
		// Every column of a delimited file stands in it, in every row.
		wide := 1
		for _, row := range rows {
			wide = max(wide, len(row))
		}
		var b strings.Builder
		b.WriteString("h" + strings.Repeat(",", wide-1) + "\n")
		for _, row := range rows {
			if len(row) == 0 {
				b.WriteString(",\n") // a short row
				continue
			}
			b.WriteString(strings.TrimSuffix(strings.Repeat("x,", len(row)), ",") + strings.Repeat(",", wide-len(row)) + "\n")
		}
		return b.String()
	}},
}

func writeHTMLClaims(_ *testing.T, _ int, rows [][]claimedCell) string {
	var b strings.Builder
	b.WriteString("<p>Before.</p><table>")
	for _, row := range rows {
		b.WriteString("<tr>")
		for _, c := range row {
			if c.before > 0 {
				fmt.Fprintf(&b, `<td colspan="%s"></td>`, digits(c.before))
			}
			fmt.Fprintf(&b, `<td colspan="%s" rowspan="%s">x</td>`, digits(c.columns), digits(c.rows))
		}
		b.WriteString("</tr>")
	}
	return b.String() + "</table><p>After.</p>"
}

// work runs do and returns what it cost: how much it allocated.
func work(do func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	do()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

const (
	fewCells  = 2000
	manyCells = 4 * fewCells
)

// inStep fails when four times the cells cost far more than four times as much.
func inStep(t *testing.T, few, many uint64, what string) {
	t.Helper()
	assert.LessOrEqual(t, many, 6*few+8<<20, "%s: %d cells cost %d bytes, and %d cells %d", what, fewCells, few, manyCells, many)
}

func readTableFile(t *testing.T, r format.DataFormatReader, tags bool, file string) []*model.Part {
	t.Helper()
	if s, ok := r.(format.SkeletonStoreEmitter); ok && tags {
		store := format.NewMemorySkeletonStore()
		defer store.Close()
		s.SetSkeletonStore(store)
	}
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(file, model.LocaleEnglish)))
	defer r.Close()
	return testutil.CollectParts(t, r.Read(t.Context()))
}

func TestTableClaims_ReadersFollowTheCells(t *testing.T) {
	for _, f := range tableFiles {
		for _, table := range claimedTables {
			t.Run(f.name+"/"+table.name, func(t *testing.T) {
				cost := func(cells int) uint64 {
					rows := table.rows(cells)
					file := f.write(t, table.columns, rows)
					var parts []*model.Part
					spent := work(func() { parts = readTableFile(t, f.reader(), f.tags, file) })
					read := 0
					for _, p := range parts {
						switch v := p.Resource.(type) {
						case *model.GroupStart:
							if c, ok := v.Properties[model.PropTableColumns]; ok {
								n, err := strconv.Atoi(c)
								require.NoError(t, err)
								assert.LessOrEqual(t, n, model.MaxTableColumns)
							}
						case *model.Block:
							if v.SourceText() == "x" {
								read++
							}
							s, ok := v.Structure()
							if !ok || s == nil {
								continue
							}
							// What is stored is within the limits already.
							at := v.TablePlace()
							assert.Contains(t, []int{0, 1, at.Columns}, s.ColSpan)
							assert.Contains(t, []int{0, 1, at.Rows}, s.RowSpan)
							if s.Cell != nil {
								assert.Equal(t, []int{at.Row, at.Column}, []int{s.Cell.Row, s.Cell.Column})
								assert.True(t, s.Cell.Columns >= 0 && s.Cell.Columns <= model.MaxTableColumns)
								assert.True(t, s.Cell.Rows >= 0 && s.Cell.Rows <= model.MaxTableRows)
							}
						}
					}
					assert.Equal(t, texts(rows), read, "every text is read")
					return spent
				}
				inStep(t, cost(fewCells), cost(manyCells), "read")
			})
		}
	}
}

// claimedParts is a crafted table as a stream of parts whose numbers nobody has
// checked, as a client can send it.
func claimedParts(columns int, rows [][]claimedCell, sheet, placed bool) []*model.Part {
	props := map[string]string{model.PropTableColumns: digits(columns), model.PropNestedColumn: digits(columns)}
	if sheet {
		props[model.PropTableSheet] = "true"
	}
	parts := []*model.Part{
		{Type: model.PartLayerStart, Resource: &model.Layer{ID: "doc1", Format: "test"}},
		{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: "t", Name: "table", Type: "table", Properties: props}},
	}
	n := 0
	for r, row := range rows {
		id := fmt.Sprintf("r%d", r)
		parts = append(parts, &model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: id, Name: "table-row", Type: "table-row"}})
		column := 0
		for _, c := range row {
			n++
			column += c.before + 1
			b := model.NewBlock(fmt.Sprintf("b%d", n), "x")
			s := &model.StructureAnnotation{Role: model.RoleTableCell, ColSpan: c.columns, RowSpan: c.rows}
			switch {
			case placed && n%2 == 0:
				b.Properties["column"] = digits(column - 1)
			case placed:
				s.Cell = &model.CellPosition{Table: "t", Row: r + 1, Column: column, Columns: columns}
			}
			b.SetStructure(s)
			parts = append(parts, &model.Part{Type: model.PartBlock, Resource: b})
		}
		parts = append(parts, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: id}})
	}
	return append(parts,
		&model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: "t"}},
		&model.Part{Type: model.PartLayerEnd, Resource: &model.Layer{ID: "doc1"}})
}

func TestTableClaims_WritersFollowTheCells(t *testing.T) {
	type sink struct {
		name string
		// perCell is the most a cell may bring with it. Markdown and DocLang write
		// each column on its own, and a cell far to the right follows up to a
		// thousand empty ones.
		perCell int
		write   func(t *testing.T, parts []*model.Part) string
	}
	var sinks []sink
	for _, w := range tableWriters {
		perCell := map[string]int{"markdown": 3 * projection.MostColumns, "doclang": 7 * projection.MostColumns}[w.name]
		sinks = append(sinks, sink{w.name, max(perCell, 500), func(t *testing.T, parts []*model.Part) string {
			return writeParts(t, w.writer(), parts)
		}})
	}
	sinks = append(sinks, sink{"the drawn document", 600, func(t *testing.T, parts []*model.Part) string {
		drawn, err := json.Marshal(projection.ProjectStream(parts))
		require.NoError(t, err)
		return strings.ReplaceAll(string(drawn), `"text":"x"`, "x")
	}}, sink{"the tables of a sheet", 300, func(t *testing.T, parts []*model.Part) string {
		grid := make([]*model.Part, 0, len(parts))
		row, column := 0, 0
		for _, p := range parts {
			b, ok := p.Resource.(*model.Block)
			if !ok {
				if g, start := p.Resource.(*model.GroupStart); start && g.Type == projection.RoleTableRow {
					row, column = row+1, 0
				}
				grid = append(grid, p)
				continue
			}
			c := model.NewBlock(b.ID, b.SourceText())
			column = max(column+1, b.TablePlace().Column)
			s, _ := b.Structure()
			c.SetGeometry(&model.GeometryAnnotation{Origin: model.OriginCellGrid, BBox: model.Rect{
				X: float64(column), Y: float64(row), W: float64(s.ColSpan) * 1e200, H: float64(s.RowSpan),
			}})
			grid = append(grid, &model.Part{Type: model.PartBlock, Resource: c})
		}
		n := 0
		return writeParts(t, html.NewWriter(), structure.SpreadsheetGridToTables(grid, &n))
	}})

	for _, sink := range sinks {
		for _, table := range claimedTables {
			for name, how := range map[string]struct{ sheet, placed bool }{
				"places": {false, true}, "no places": {false, false}, "a sheet": {true, true},
			} {
				t.Run(sink.name+"/"+table.name+"/"+name, func(t *testing.T) {
					cost := func(cells int) uint64 {
						rows := table.rows(cells)
						parts := claimedParts(table.columns, rows, how.sheet, how.placed)
						var out string
						spent := work(func() { out = sink.write(t, parts) })
						assert.GreaterOrEqual(t, strings.Count(out, "x"), texts(rows), "every text is written")
						assert.Less(t, len(out), sink.perCell*cells+1<<20)
						return spent
					}
					inStep(t, cost(fewCells), cost(manyCells), "write")
				})
			}
		}
	}
}
