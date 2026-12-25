package docling_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats/docling"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/internal/testutil/tabletest"
	"github.com/neokapi/neokapi/core/model"
)

func readTable(t *testing.T, rows, columns int, cells ...map[string]any) []*model.Part {
	t.Helper()
	doc, err := json.Marshal(map[string]any{
		"schema_name": "DoclingDocument", "version": "1.0.0", "name": "a",
		"body": map[string]any{"self_ref": "#/body", "children": []any{
			map[string]any{"$ref": "#/texts/0"}, map[string]any{"$ref": "#/tables/0"}, map[string]any{"$ref": "#/texts/1"},
		}},
		"texts": []any{
			map[string]any{"self_ref": "#/texts/0", "label": "text", "text": "Before."},
			map[string]any{"self_ref": "#/texts/1", "label": "text", "text": "After."},
		},
		"tables": []any{map[string]any{"self_ref": "#/tables/0", "label": "table", "data": map[string]any{
			"num_rows": rows, "num_cols": columns, "table_cells": cells,
		}}},
	})
	require.NoError(t, err)
	r := docling.NewReader()
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(string(doc), model.LocaleEnglish)))
	defer r.Close()
	return testutil.CollectParts(t, r.Read(t.Context()))
}

func cell(row, column int, text string, spans ...int) map[string]any {
	c := map[string]any{"text": text, "start_row_offset_idx": row, "start_col_offset_idx": column, "row_span": 1, "col_span": 1}
	if len(spans) == 2 {
		c["col_span"], c["row_span"] = spans[0], spans[1]
	}
	return c
}

func TestTable_KeepsItsEmptyCells(t *testing.T) {
	for _, tc := range tabletest.Plain {
		t.Run(tc.Name, func(t *testing.T) {
			var cells []map[string]any
			for r, row := range tc.Rows {
				for c, text := range row {
					cells = append(cells, cell(r, c, text))
				}
			}
			parts := readTable(t, len(tc.Rows), len(tc.Rows[0]), cells...)
			assert.Equal(t, []tabletest.Table{tabletest.Drawn(tc.Rows)}, tabletest.Draw(t, parts))
		})
	}
}

func TestTable_MergedCells(t *testing.T) {
	parts := readTable(t, 3, 3,
		cell(0, 0, "Group", 1, 3), cell(0, 1, "Details", 2, 1),
		cell(1, 1, ""), cell(1, 2, ""),
		cell(2, 1, ""), cell(2, 2, "Two"))
	assert.Equal(t, []tabletest.Table{{"Group<1x3> | Details<2x1>", "- | -", "- | Two"}}, tabletest.Draw(t, parts))
}

func TestTable_ClaimsNoTableHas(t *testing.T) {
	const huge = 1 << 40
	parts := readTable(t, huge, huge, cell(0, 0, "A", huge, huge), cell(huge-1, 0, "B"), cell(-1, 0, "C"), cell(1, huge-1, "D"))
	assert.Less(t, len(parts), 100)
	got := tabletest.FromGroups(parts)
	require.Len(t, got, 1)
	assert.Len(t, got[0], 3)
}
