package html_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	htmlfmt "github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/internal/testutil/tabletest"
	"github.com/neokapi/neokapi/core/model"
)

// readPage reads a page as a tree, or tag by tag as a page that is written back
// is read.
func readPage(t *testing.T, page string, tags bool) []*model.Part {
	t.Helper()
	r := htmlfmt.NewReader()
	if tags {
		store, err := format.NewSkeletonStore()
		require.NoError(t, err)
		t.Cleanup(func() { _ = store.Close() })
		r.SetSkeletonStore(store)
	}
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(page, model.LocaleEnglish)))
	defer r.Close()
	return testutil.CollectParts(t, r.Read(t.Context()))
}

func pageTable(rows [][]string) string {
	var b strings.Builder
	b.WriteString("<table>\n")
	for _, row := range rows {
		b.WriteString("<tr>")
		for _, text := range row {
			b.WriteString("<td>" + text + "</td>")
		}
		b.WriteString("</tr>\n")
	}
	return b.String() + "</table>"
}

func TestTable_KeepsItsEmptyCells(t *testing.T) {
	for _, tc := range tabletest.Plain {
		t.Run(tc.Name, func(t *testing.T) {
			page := "<p>Before.</p>\n" + pageTable(tc.Rows) + "\n<p>After.</p>"
			want := []tabletest.Table{tabletest.Drawn(tc.Rows)}
			assert.Equal(t, want, tabletest.Draw(t, readPage(t, page, false)))
			assert.Equal(t, want, fromBlocks(t, readPage(t, page, true)), "read tag by tag")
			assert.Equal(t, want, fromBlocks(t, readPage(t, pageTable(tc.Rows)+"<p>After.</p>", true)), "at the start")
		})
	}
}

func TestTable_Pages(t *testing.T) {
	for name, tc := range map[string]struct {
		page string
		want []tabletest.Table
	}{
		"merged cells": {
			`<table><tr><th rowspan=3>Group</th><th colspan=2>Details</th></tr>
			<tr><td></td><td></td></tr><tr><td></td><td>Two</td></tr></table>`,
			[]tabletest.Table{{"Group<1x3> | Details<2x1>", "- | -", "- | Two"}},
		},
		"an empty cell over two rows": {
			`<table><tr><td rowspan=2></td><td>A</td></tr><tr><td>B</td></tr></table>`,
			[]tabletest.Table{{"- | A", "- | B"}},
		},
		"a heading over more columns than there are": {
			`<table><tr><th colspan=100>All</th></tr><tr><td>A</td><td></td><td>B</td></tr></table>`,
			[]tabletest.Table{{"All<3x1>", "A | - | B"}},
		},
		"a cell that says it covers the rows of the next part": {
			`<table><thead><tr><th rowspan=9>A</th><th>B</th></tr></thead><tbody><tr><td></td><td>C</td></tr></tbody></table>`,
			[]tabletest.Table{{"A<1x2> | B", "C"}},
		},
		"several paragraphs in a cell": {
			`<table><tr><td></td><td><p>One</p><p>Two</p></td></tr><tr><td><p>Three</p></td><td></td></tr></table>`,
			[]tabletest.Table{{"- | One / Two", "Three | -"}},
		},
		"no end tags": {
			"<table><tr><td>A<td><td>B<tr><td><td>C<td></table>",
			[]tabletest.Table{{"A | - | B", "- | C | -"}},
		},
		"cells that close themselves": {
			`<table><tr><td/><td>A</td></tr><tr><td>B</td><td/></tr></table>`,
			[]tabletest.Table{{"- | A", "B | -"}},
		},
		"a caption": {
			`<table><caption>Prices</caption><tr><td></td><td>A</td></tr></table>`,
			[]tabletest.Table{{"- | A"}},
		},
		"rows without a table body": {
			`<table><thead><tr><th></th><th>Head</th></tr></thead><tfoot><tr><td>Sum</td><td></td></tr></tfoot></table>`,
			[]tabletest.Table{{"- | Head", "Sum | -"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, fromBlocks(t, readPage(t, tc.page, false)))
			assert.Equal(t, tc.want, fromBlocks(t, readPage(t, tc.page, true)), "read tag by tag")
			assert.Equal(t, tc.want, tabletest.FromGroups(readPage(t, tc.page, false)))
		})
	}
}

func TestTable_InsideACell(t *testing.T) {
	page := `<table><tr><td></td><td>Above<table><tr><td></td><td>Inner</td></tr></table>Below</td><td></td></tr></table>`
	want := []tabletest.Table{{"- | Above / [table] / Below | -"}, {"- | Inner"}}
	assert.Equal(t, want, tabletest.FromGroups(readPage(t, page, false)))
	for _, tags := range []bool{false, true} {
		at := map[string]model.CellPosition{}
		for _, p := range readPage(t, page, tags) {
			if b, ok := p.Resource.(*model.Block); ok {
				s, _ := b.Structure()
				at[b.SourceText()] = *s.Cell
			}
		}
		assert.Equal(t, 2, at["Above"].Column)
		assert.Equal(t, 2, at["Below"].Column)
		assert.Equal(t, 3, at["Below"].Columns)
		assert.Equal(t, 2, at["Inner"].Columns)
		assert.Equal(t, at["Above"].Table, at["Below"].Table)
		assert.NotEqual(t, at["Above"].Table, at["Inner"].Table)
	}
}

// A page can claim any span, and can open and never close.
func TestTable_ClaimsNoTableHas(t *testing.T) {
	many := strings.Repeat(`<td colspan=9999999 rowspan=9999999>x</td>`, 20_000)
	for name, page := range map[string]string{
		"one row":   `<table><tr>` + many + `</table>`,
		"many rows": `<table>` + strings.Repeat(`<tr><td colspan=9999999 rowspan=9999999>x</td></tr>`, 20_000),
		"no rows":   `<table>` + many,
	} {
		t.Run(name, func(t *testing.T) {
			for _, tags := range []bool{false, true} {
				blocks := testutil.FilterBlocks(readPage(t, page, tags))
				require.Len(t, blocks, 20_000)
				for _, b := range blocks {
					s, _ := b.Structure()
					if s.Cell != nil {
						assert.LessOrEqual(t, s.ColSpan, 1000)
						assert.LessOrEqual(t, s.Cell.Column, model.MaxTableColumns)
					}
				}
			}
		})
	}
}

func fromBlocks(t *testing.T, parts []*model.Part) []tabletest.Table {
	t.Helper()
	return tabletest.FromBlocks(t, testutil.FilterBlocks(parts))
}
