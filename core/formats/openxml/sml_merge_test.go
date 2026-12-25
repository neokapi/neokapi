package openxml

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The scan pass reads a worksheet once for the two facts document order cannot
// give the parse: the merged ranges (<mergeCells> follows <sheetData>) and the
// grid's width (the last cell settles it).
func TestScanWorksheet(t *testing.T) {
	data := `<worksheet><sheetData>` +
		`<row r="1"><c r="A1"/><c r="C1"/></row>` +
		`<row r="3"><c r="B3"/><c r="E3"/></row>` +
		`</sheetData><mergeCells count="2">` +
		`<mergeCell ref="B3:B5"/><mergeCell ref="A1:C1"/></mergeCells></worksheet>`

	scan := &sheetScan{}
	require.NoError(t, new(smlParser).scanWorksheet(t.Context(), strings.NewReader(data), scan, nil))
	assert.Equal(t, mergedRanges{{col: 0, row: 0, cols: 3, rows: 1}, {col: 1, row: 2, cols: 1, rows: 3}}, scan.merges)
	assert.Equal(t, 5, scan.width, "the furthest cell is E, so the grid is 5 columns wide")
	assert.Equal(t, "true false false false", covered(scan, "B1", "D1", "A1", "Q1"))
	assert.Equal(t, "false false false true false true false", covered(scan, "B1x", "", "B3", "B4", "A4", "B5", "B6"))
}

// covered asks for each cell in turn whether a merged range covers it.
func covered(scan *sheetScan, refs ...string) string {
	sweep := scan.sweep()
	out := make([]string, len(refs))
	for i, ref := range refs {
		out[i] = strconv.FormatBool(sweep.covers(ref))
	}
	return strings.Join(out, " ")
}

// Whatever a file states as its ranges, each cell of it has an answer. A cell out
// of the order of the rows is one the sheet shows.
func TestMergedRanges_AsStated(t *testing.T) {
	stated := func(refs ...string) *sheetScan {
		p, scan := &smlParser{}, &sheetScan{width: 4}
		for _, ref := range refs {
			scan.addMerged(ref, &p.merged)
		}
		scan.finish()
		return scan
	}
	whole := stated("A1:XFD1048576")
	cols, rows, _ := whole.merges.at(0, 0)
	assert.Equal(t, []int{maxSheetColumns, model.MaxTableRows}, []int{cols, rows})
	assert.Equal(t, "false true true true", covered(whole, "A1", "D1", "A2", "D1048576"))
	assert.Equal(t, "true false true", covered(whole, "B3", "B2", "C3"), "a row above the last one")
	assert.Equal(t, "true false true", covered(stated("A1:D2", "B2:C3"), "A2", "B2", "C2"), "ranges over one another")
	assert.Equal(t, "true false", covered(stated("A1:B1", "A1:A5"), "B1", "A2"), "two ranges of one cell")
	assert.Empty(t, stated("A1", "B2:A1", "A1048577:B1048578", "A1:", ":B2", "A0:B1", "").merges)
	assert.Equal(t, mergedRange{rows: 2, cols: 1, row: 1048574}, stated("A1048575:A9999999999").merges[0])
}

// A small workbook can state a merged range over every cell of each of many
// sheets. What the reader keeps grows with the ranges, and not with the cells they
// claim.
func TestMergedRanges_ManySheets(t *testing.T) {
	allocated := func(sheets int, ranges ...string) float64 {
		var merge strings.Builder
		for _, r := range ranges {
			merge.WriteString(`<mergeCell ref="` + r + `"/>`)
		}
		parts, tabs := make([]string, sheets), make([]int, sheets)
		for i := range parts {
			parts[i] = `<sheetData>` + rowOf(1, 0, 1) + rowOf(2, 1) + `</sheetData><mergeCells>` + merge.String() + `</mergeCells>`
			tabs[i] = i + 1
		}
		book := workbookOf(t, []string{`<t>One</t>`, `<t>Two</t>`}, parts, tabs)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		blocks := where(readXLSXBytes(t, book))
		runtime.ReadMemStats(&after)
		assert.Equal(t, "1A1 One", strings.TrimSuffix(blocks[1], fmt.Sprintf(" +%d", sheets-1)))
		return float64(after.TotalAlloc-before.TotalAlloc) / 1e6
	}
	allocated(1, "A1:B2") // the first read fills caches
	small := allocated(300, "A1:B2")
	for _, claimed := range []string{"A1:SR512", "A1:XFD1048576"} {
		large := allocated(300, claimed)
		t.Logf("300 sheets: %.1f MB with A1:B2, %.1f MB with %s", small, large, claimed)
		assert.Less(t, large, 1.2*small, claimed)
	}
}

// The ranges of all sheets together have a limit, and a range past it is left out.
func TestMergedRanges_Limit(t *testing.T) {
	p := &smlParser{}
	kept := 0
	for range 40 {
		scan := &sheetScan{width: maxSheetColumns}
		for i := range 1 << 15 {
			scan.addMerged(fmt.Sprintf("A%d:B%d", i+1, i+1), &p.merged)
		}
		scan.addMerged("A40000:XFD40000", &p.merged)
		scan.finish()
		kept += len(scan.merges)
	}
	assert.Equal(t, maxMerged, p.merged)
	assert.Less(t, kept, maxMerged)
	assert.Greater(t, kept, maxMerged*9/10)
}

// What a merged range is charged with is what a sweep spends on it, whatever
// cells the sheet has after its ranges.
func TestMergedRanges_ACellAfterThem(t *testing.T) {
	sheet := func(before, after string) (*smlParser, *sheetScan) {
		p, scan := &smlParser{}, &sheetScan{}
		data := `<worksheet><sheetData><row r="1">` + before + `</row></sheetData><mergeCells>` + strings.Repeat(`<mergeCell ref="A1:XFD9"/>`, 5) + `</mergeCells>` +
			`<sheetData><row r="2">` + after + `</row></sheetData></worksheet>`
		require.NoError(t, p.scanWorksheet(t.Context(), strings.NewReader(data), scan, nil))
		return p, scan
	}
	p, scan := sheet(`<c r="A1"/>`, `<c r="XFD2"/>`)
	assert.Equal(t, maxSheetColumns, scan.width, "the grid holds each cell")
	assert.Len(t, scan.sweep().until, 1)
	assert.Equal(t, 5, p.merged)
	assert.Equal(t, "true false", covered(scan, "A2", "XFD2"))

	p, scan = sheet(``, `<c r="XFD2"/>`)
	assert.Empty(t, scan.sweep().until, "no cell comes before the ranges")
	assert.Equal(t, 5*(1+maxSheetColumns/16), p.merged)
}

// rezipWithMergedHeader rebuilds the fixture xlsx, injecting a <mergeCells>
// range that merges the A1:B1 header into one banner cell.
func rezipWithMergedHeader(t *testing.T, src []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	require.NoError(t, err)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		body, err := io.ReadAll(rc)
		rc.Close()
		require.NoError(t, err)
		if f.Name == "xl/worksheets/sheet1.xml" {
			body = []byte(strings.Replace(string(body), "</sheetData>",
				`</sheetData><mergeCells count="1"><mergeCell ref="A1:B1"/></mergeCells>`, 1))
		}
		w, err := zw.Create(f.Name)
		require.NoError(t, err)
		_, err = w.Write(body)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func TestWorksheetMergedCellGeometry(t *testing.T) {
	src, err := os.ReadFile("testdata/EksempelFiltrering.xlsx")
	require.NoError(t, err)
	merged := rezipWithMergedHeader(t, src)

	r := NewReader()
	doc := &model.RawDocument{URI: "merged.xlsx", SourceLocale: model.LocaleEnglish, Reader: io.NopCloser(bytes.NewReader(merged))}
	require.NoError(t, r.Open(context.Background(), doc))

	var a1 *model.Block
	for res := range r.Read(context.Background()) {
		require.NoError(t, res.Error)
		if res.Part == nil || res.Part.Type != model.PartBlock {
			continue
		}
		b, _ := res.Part.Resource.(*model.Block)
		if g, ok := b.Geometry(); ok && g.Page == 1 && g.BBox.X == 0 && g.BBox.Y == 0 {
			a1 = b
		}
	}
	require.NotNil(t, a1, "the cell A1 should be emitted")
	g, ok := a1.Geometry()
	require.True(t, ok)
	assert.Equal(t, float64(2), g.BBox.W, "merged A1:B1 spans two columns in geometry")
	assert.Equal(t, float64(1), g.BBox.H)
}
