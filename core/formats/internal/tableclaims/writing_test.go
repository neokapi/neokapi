package tableclaims_test

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/asciidoc"
	"github.com/neokapi/neokapi/core/formats/doclang"
	"github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/formats/markdown"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/internal/testutil/tabletest"
	"github.com/neokapi/neokapi/core/model"
)

// tableWriters are the writers that build a table of their own from the table of
// another format, with a reader for what they wrote.
var tableWriters = []struct {
	name   string
	writer func() format.DataFormatWriter
	reader func() format.DataFormatReader
}{
	{"markdown", func() format.DataFormatWriter { return markdown.NewWriter() }, func() format.DataFormatReader { return markdown.NewReader() }},
	{"html", func() format.DataFormatWriter { return html.NewWriter() }, func() format.DataFormatReader { return html.NewReader() }},
	{"asciidoc", func() format.DataFormatWriter { return asciidoc.NewWriter() }, func() format.DataFormatReader { return asciidoc.NewReader() }},
	{"doclang", func() format.DataFormatWriter { return doclang.NewWriter() }, func() format.DataFormatReader { return doclang.NewReader() }},
}

func writeParts(t *testing.T, w format.DataFormatWriter, parts []*model.Part) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, w.SetOutputWriter(&buf))
	require.NoError(t, w.Write(t.Context(), testutil.PartsToChannel(parts)))
	require.NoError(t, w.Close())
	return buf.String()
}

type tableParts struct {
	parts []*model.Part
	grid  model.Grid
	row   int
	n     int
}

func newTable(columns int) *tableParts {
	b := &tableParts{grid: model.NewGrid(columns)}
	b.parts = []*model.Part{
		{Type: model.PartLayerStart, Resource: &model.Layer{ID: "doc1", Format: "test"}},
		{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: "t", Name: "table", Type: "table", Properties: b.grid.Properties()}},
	}
	return b
}

func (b *tableParts) openRow() {
	b.row++
	b.parts = append(b.parts, &model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: "r" + strconv.Itoa(b.row), Name: "table-row", Type: "table-row"}})
}

func (b *tableParts) cell(column int, text string, spans ...int) {
	b.n++
	block := model.NewBlock(fmt.Sprintf("b%d", b.n), text)
	block.Name = block.ID
	block.SetSemanticRole(model.RoleTableCell, 0)
	if b.row == 1 {
		block.SetSemanticRole(model.RoleTableHeader, 0)
	}
	b.grid.Place(block, b.row, column)
	if s, _ := block.Structure(); len(spans) == 2 {
		s.ColSpan, s.RowSpan = spans[0], spans[1]
	}
	b.parts = append(b.parts, &model.Part{Type: model.PartBlock, Resource: block})
}

func (b *tableParts) closeRow() {
	b.parts = append(b.parts, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: "r" + strconv.Itoa(b.row)}})
}

func (b *tableParts) end() []*model.Part {
	return append(b.parts,
		&model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: "t"}},
		&model.Part{Type: model.PartLayerEnd, Resource: &model.Layer{ID: "doc1"}})
}

// A cell keeps its column whatever format the table is written to, so no text
// ends up under another heading.
func TestTableWriters_KeepEveryCellInItsColumn(t *testing.T) {
	for _, w := range tableWriters {
		for _, tc := range tabletest.Plain {
			t.Run(w.name+"/"+tc.Name, func(t *testing.T) {
				b := newTable(len(tc.Rows[0]))
				for _, row := range tc.Rows {
					b.openRow()
					for i, text := range row {
						if text != "" {
							b.cell(i+1, text)
						}
					}
					b.closeRow()
				}
				out := writeParts(t, w.writer(), b.end())
				r := w.reader()
				require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(out, model.LocaleEnglish)))
				defer r.Close()
				rows := tc.Rows
				if w.name == "markdown" && strings.Join(rows[0], "") == "" {
					// Markdown has no table without a heading row, and nothing says
					// that this row is one.
					rows = append([][]string{make([]string, len(rows[0]))}, rows...)
				}
				assert.Equal(t, []tabletest.Table{tabletest.Drawn(rows)},
					tabletest.FromGroups(testutil.CollectParts(t, r.Read(t.Context()))), out)
			})
		}
	}
}

// A cell of a document can hold several texts and a table, and a text can hold
// what separates the cells of a format.
func TestTableWriters_WhatACellHolds(t *testing.T) {
	b := newTable(3)
	b.openRow()
	b.cell(2, "Name")
	b.cell(3, "Phone")
	b.closeRow()
	b.openRow()
	b.cell(1, "one")
	b.cell(1, "two")
	b.cell(3, "5|5")
	b.closeRow()
	b.openRow()
	b.closeRow()
	b.openRow()
	b.cell(2, "above")
	b.parts = append(b.parts,
		&model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: "in", Name: "table", Type: "table", Properties: map[string]string{model.PropTableColumns: "2", model.PropNestedColumn: "2"}}},
		&model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: "in1", Name: "table-row", Type: "table-row"}})
	b.cell(2, "inside")
	b.parts = append(b.parts, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: "in1"}}, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: "in"}})
	b.closeRow()
	parts := b.end()

	want := map[string]string{
		"markdown": "|  | Name | Phone |\n| --- | --- | --- |\n| one<br>two |  | 5\\|5 |\n|  |  |  |\n|  | above<br>inside |  |\n",
		"html": "<table>\n  <tr><td></td><th>Name</th><th>Phone</th></tr>\n  <tr><td><p>one</p><p>two</p></td><td></td><td>5|5</td></tr>\n" +
			"  <tr><td></td><td></td><td></td></tr>\n" +
			"  <tr><td></td><td><p>above</p><table><tr><td></td><td>inside</td></tr></table></td><td></td></tr>\n</table>\n",
		"asciidoc": "[%header,cols=3]\n|===\n|\n| Name\n| Phone\n| one +\ntwo\n|\n| 5\\|5\n|\n|\n|\n|\n| above +\ninside\n|\n|===\n",
		"doclang": "  <table>\n    <ecel/><ched/>Name<ched/>Phone<nl/>\n    <fcel/>one two<ecel/><fcel/>5|5<nl/>\n" +
			"    <ecel/><ecel/><ecel/><nl/>\n    <ecel/><fcel/>above inside<ecel/><nl/>\n  </table>\n",
	}
	for _, w := range tableWriters {
		t.Run(w.name, func(t *testing.T) {
			assert.Contains(t, writeParts(t, w.writer(), parts), want[w.name])
		})
	}
}
