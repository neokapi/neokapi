package formats_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
)

// writeAs writes parts as a file of another format.
func writeAs(t *testing.T, reg *registry.FormatRegistry, parts []*model.Part, format string, locale model.LocaleID) string {
	t.Helper()
	w, err := reg.NewWriter(registry.FormatID(format))
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, w.SetOutputWriter(&buf))
	w.SetLocale(locale)
	ch := make(chan *model.Part, len(parts))
	for _, p := range parts {
		ch <- p
	}
	close(ch)
	require.NoError(t, w.Write(context.Background(), ch))
	require.NoError(t, w.Close())
	return buf.String()
}

// The columns of a table stay where they stand when a file becomes one of another
// format that can say so.
func TestConvert_KeepsTheSidesOfTableColumns(t *testing.T) {
	files := map[string]string{
		"markdown": "| Item | Kind | Price |\n| --- | :---: | ---: |\n| Rope | new | 12 |\n| Wire |  | 9 |",
		"asciidoc": "[%header,cols=\"1,^1,>1\"]\n|===\n| Item\n| Kind\n| Price\n| Rope\n| new\n| 12\n| Wire\n|\n| 9\n|===\n",
		"html": `<table><tr><th>Item</th><th style="text-align:center">Kind</th><th style="text-align:right">Price</th></tr>` +
			`<tr><td>Rope</td><td style="text-align:center">new</td><td style="text-align:right">12</td></tr>` +
			`<tr><td>Wire</td><td></td><td style="text-align:right">9</td></tr></table>`,
	}
	reg := convRegistry()
	for from, file := range files {
		for to, want := range files {
			if from == to {
				continue
			}
			t.Run(from+" to "+to, func(t *testing.T) {
				r, err := reg.NewReader(registry.FormatID(from))
				require.NoError(t, err)
				out := writeAs(t, reg, readTableFile(t, r, false, file), to, "")
				if to == "html" {
					assert.Contains(t, strings.ReplaceAll(strings.ReplaceAll(out, "\n", ""), "  ", ""), want)
					return
				}
				assert.Equal(t, strings.TrimSpace(want), strings.TrimSpace(out))
			})
		}
	}
}

func TestConvert_SidesOfATable(t *testing.T) {
	reg := convRegistry()
	for _, tc := range []struct{ name, file, markdown, asciidoc string }{
		{
			"a heading that is centred over texts that are not",
			`<tr><th align="center">A</th><th align="center">B</th></tr><tr><td>1</td><td align="right">2</td></tr>`,
			"| A | B |\n| --- | ---: |\n| 1 | 2 |",
			"[%header,cols=\"1,>1\"]\n|===\n^| A\n^| B\n| 1\n| 2\n|===",
		},
		{
			"cells of one column that differ",
			`<tr><td align="center">1</td><td align="right">2</td></tr><tr><td align="right">3</td><td align="right">4</td></tr>`,
			"|  |  |\n| --- | ---: |\n| 1 | 2 |\n| 3 | 4 |",
			"[cols=\"1,>1\"]\n|===\n^| 1\n| 2\n>| 3\n| 4\n|===",
		},
		{
			"a cell at the start of a column that is not",
			`<tr><th>A</th></tr><tr><td align="right">1</td></tr><tr><td align="right">2</td></tr>`,
			"| A |\n| ---: |\n| 1 |\n| 2 |",
			"[%header,cols=\">1\"]\n|===\n<| A\n| 1\n| 2\n|===",
		},
		{
			"a merged cell",
			`<tr><td colspan="2" align="center">A</td></tr><tr><td align="right">1</td><td>2</td></tr>`,
			"|  |  |\n| ---: | --- |\n| A |  |\n| 1 | 2 |",
			"[cols=\">1,1\"]\n|===\n2+^| A\n| 1\n| 2\n|===",
		},
		{
			"text from right to left",
			`<tr dir="rtl"><td align="left">حبل</td><td align="right">حبل</td></tr>`,
			"|  |  |\n| :--- | --- |\n| حبل | حبل |",
			"[cols=\"<1,1\"]\n|===\n| حبل\n| حبل\n|===",
		},
		{
			"justified text",
			`<tr><td style="text-align:justify">A</td></tr>`,
			"|  |\n| --- |\n| A |",
			"[cols=1]\n|===\n| A\n|===",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := reg.NewReader("html")
			require.NoError(t, err)
			parts := readTableFile(t, r, false, "<table>"+tc.file+"</table>")
			assert.Equal(t, tc.markdown, strings.TrimSpace(writeAs(t, reg, parts, "markdown", "")))
			assert.Equal(t, tc.asciidoc, strings.TrimSpace(writeAs(t, reg, parts, "asciidoc", "")))
		})
	}
}

// The side is the one of the text that is written: a text at its end is at the
// left where the translation runs from right to left.
func TestConvert_SidesFollowTheTranslation(t *testing.T) {
	reg := convRegistry()
	r, err := reg.NewReader("markdown")
	require.NoError(t, err)
	parts := readTableFile(t, r, false, "| A |\n|---:|\n| b |\n")
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok {
			b.SetTargetText("ar", "حبل")
		}
	}
	assert.Contains(t, writeAs(t, reg, parts, "markdown", "ar"), "| :--- |")
	assert.Contains(t, writeAs(t, reg, parts, "asciidoc", "ar"), `cols="<1"`)
	assert.Contains(t, writeAs(t, reg, parts, "html", "ar"), `<td style="text-align:left">حبل</td>`)
	assert.Contains(t, writeAs(t, reg, parts, "html", ""), `<td style="text-align:right">b</td>`)
}
