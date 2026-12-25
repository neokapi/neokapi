package epub_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/epub"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/internal/testutil/looktest"
	"github.com/neokapi/neokapi/core/model"
)

// The chapters of a book state how their texts look in style sheets they share,
// each a part of the book.
func TestAppearance_StyleSheets(t *testing.T) {
	const chapter = `<html xmlns="http://www.w3.org/1999/xhtml"><head><link rel="stylesheet" type="text/css" href="../Styles/my%20book.css"/>` +
		`<link rel="stylesheet" href="http://example.com/x.css"/><link rel="stylesheet" href="gone.css"/><link rel="stylesheet" href="/OEBPS/Styles/more.css#x"/></head>` +
		`<body><h1 class="t">Tides</h1><p class="note">High <b>today</b></p><p>Low</p><table><tr><td class="mark">West</td><td class="mark"></td></tr></table></body></html>`
	data := makeZip(t, map[string]string{
		"META-INF/container.xml": containerXML,
		"OEBPS/content.opf": `<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><manifest>` +
			`<item id="a" href="Text/a.xhtml" media-type="application/xhtml+xml"/><item id="b" href="Text/b.xhtml" media-type="application/xhtml+xml"/>` +
			`</manifest><spine><itemref idref="a"/><itemref idref="b"/><itemref idref="a"/></spine></package>`,
		"OEBPS/Text/a.xhtml":       chapter,
		"OEBPS/Text/b.xhtml":       chapter,
		"OEBPS/Styles/my book.css": `.t{text-align:center;color:#2f6b9a} .note{background:#fff4e5} td.mark{background:#e6f2f2}`,
		"OEBPS/Styles/more.css":    `.note b{color:#c00000}`,
	})
	want := []string{"Tides {center #2f6b9a}", "High today {on #fff4e5} [today: #c00000]", "Low", "West {cell #e6f2f2} blank 1,2+1 #e6f2f2"}

	for _, tags := range []bool{false, true} {
		r := epub.NewReader()
		r.SetSubfilterResolver(htmlResolver{})
		if tags {
			r.SetSkeletonStore(format.NewMemorySkeletonStore())
		}
		require.NoError(t, r.Open(t.Context(), rawDocFromBytes(data, model.LocaleEnglish)))
		got := looktest.Lines(testutil.CollectBlocks(t, r.Read(t.Context())))
		require.NoError(t, r.Close())
		assert.Equal(t, append(want, want...), got, "a part that is named again is not read again")
	}
}

// A book has one budget for all of its style sheets, wherever they are. The
// chapters after it is spent keep what their own elements state.
func TestAppearance_ManyStyleSheets(t *testing.T) {
	const body = `</head><body><p>High</p><p style="color:red">Low</p></body></html>`
	var sheet strings.Builder
	sheet.WriteString("p{text-align:center}")
	for i := range 15_000 {
		fmt.Fprintf(&sheet, ".c%d{color:red}", i*i)
	}
	full := sheet.String()
	for name, chapters := range map[string][2]string{
		"beside the chapters": {`<html><head><link rel="stylesheet" href="a.css"/>` + body, `<html><head><link rel="stylesheet" href="b.css"/>` + body},
		"in the chapters":     {`<html><head><style>` + full + `</style>` + body, `<html><head><style>` + full + `</style>` + body},
	} {
		t.Run(name, func(t *testing.T) {
			data := makeZip(t, map[string]string{
				"META-INF/container.xml": containerXML,
				"OEBPS/content.opf": `<package xmlns="http://www.idpf.org/2007/opf"><manifest><item id="a" href="a.xhtml"/><item id="b" href="b.xhtml"/></manifest>` +
					`<spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
				"OEBPS/a.xhtml": chapters[0], "OEBPS/b.xhtml": chapters[1], "OEBPS/a.css": full, "OEBPS/b.css": full,
			})
			r := epub.NewReader()
			r.SetSubfilterResolver(htmlResolver{})
			require.NoError(t, r.Open(t.Context(), rawDocFromBytes(data, model.LocaleEnglish)))
			defer r.Close()
			assert.Equal(t, []string{"High {center}", "Low {center #ff0000}", "High", "Low {#ff0000}"}, looktest.Lines(testutil.CollectBlocks(t, r.Read(t.Context()))))
		})
	}
}
