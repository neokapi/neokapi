package openxml

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/internal/testutil/tabletest"
	"github.com/neokapi/neokapi/core/model"
)

func slideCell(attrs, text string) string {
	content := `<a:p/>`
	if text != "" {
		content = `<a:p><a:r><a:t>` + text + `</a:t></a:r></a:p>`
	}
	return `<a:tc` + attrs + `><a:txBody><a:bodyPr/>` + content + `</a:txBody><a:tcPr/></a:tc>`
}

func readSlideTable(t *testing.T, columns int, rows ...string) []*model.Part {
	t.Helper()
	body := `<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="4" name="Table"/><p:cNvGraphicFramePr/><p:nvPr/></p:nvGraphicFramePr>` +
		`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/table"><a:tbl><a:tblPr/>` +
		`<a:tblGrid>` + strings.Repeat(`<a:gridCol w="100"/>`, columns) + `</a:tblGrid><a:tr h="1">` + strings.Join(rows, `</a:tr><a:tr h="1">`) +
		`</a:tr></a:tbl></a:graphicData></a:graphic></p:graphicFrame>`
	reader := NewReader()
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromReader(minimalPPTX(t, body), "a.pptx", model.LocaleEnglish)))
	defer reader.Close()
	return testutil.CollectParts(t, reader.Read(t.Context()))
}

func TestSlideTable_KeepsItsEmptyCells(t *testing.T) {
	for _, tc := range tabletest.Plain {
		t.Run(tc.Name, func(t *testing.T) {
			rows := make([]string, len(tc.Rows))
			for i, row := range tc.Rows {
				for _, text := range row {
					rows[i] += slideCell("", text)
				}
			}
			want := []tabletest.Table{tabletest.Drawn(tc.Rows)}
			parts := readSlideTable(t, len(tc.Rows[0]), rows...)
			if tc.Name == "one empty cell" || tc.Name == "no text in any cell" {
				// A slide with no text has no block that could say it.
				assert.Equal(t, want, tabletest.FromGroups(parts))
				return
			}
			assert.Equal(t, want, tabletest.Draw(t, parts))
		})
	}
}

func TestSlideTable_MergedCells(t *testing.T) {
	assert.Equal(t, []tabletest.Table{{"Contact | Details<2x1>", "A | - | -"}}, tabletest.Draw(t, readSlideTable(t, 3,
		slideCell("", "Contact")+slideCell(` gridSpan="2"`, "Details")+slideCell(` hMerge="1"`, ""),
		slideCell("", "A")+slideCell("", "")+slideCell("", ""))))
	assert.Equal(t, []tabletest.Table{{"Group<1x3> | One | -", "- | -", "- | Two"}}, tabletest.Draw(t, readSlideTable(t, 3,
		slideCell(` rowSpan="3"`, "Group")+slideCell("", "One")+slideCell("", ""),
		slideCell(` vMerge="1"`, "")+slideCell("", "")+slideCell("", ""),
		slideCell(` vMerge="1"`, "")+slideCell("", "")+slideCell("", "Two"))))
}
