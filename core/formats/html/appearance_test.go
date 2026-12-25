package html_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	htmlfmt "github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/formats/internal/css"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/internal/testutil/looktest"
	"github.com/neokapi/neokapi/core/model"
)

// looksBothWays reads a page as a tree and tag by tag, which have to agree.
func looksBothWays(t *testing.T, page string) []string {
	t.Helper()
	tree := looktest.Lines(testutil.FilterBlocks(readPage(t, page, false)))
	assert.Equal(t, tree, looktest.Lines(testutil.FilterBlocks(readPage(t, page, true))), "read tag by tag")
	return tree
}

// plenty is so much plain text that it is what most of a page looks like.
var plenty = "<p>" + strings.TrimSpace(strings.Repeat("Plain words. ", 40)) + "</p>"

func TestAppearance_Text(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"nothing stated":            {`<p>Plain text</p>`, "Plain text"},
		"a style on some words":     {`<p>Pay <span style="color:#c00">now</span> please</p>`, "Pay now please [now: #cc0000]"},
		"the second of two":         {`<p>now or <b style="color:red">now</b></p>`, "now or now [now: #ff0000]"},
		"all of it":                 {`<p><span style="color:red">Pay</span><span style="color:rgb(255 0 0)"> now</span></p>`, "Pay now {#ff0000}"},
		"font":                      {`<p><font color="#0000FF" size="5">Large</font> and <font size="-2">small</font></p>`, "Large and small [Large: #0000ff x-large] [small: x-small]"},
		"behind some words":         {`<p>See <span style="background: yellow none">page 4</span></p>`, "See page 4 [page 4: on #ffff00]"},
		"in a <mark>":               {`<p>See <mark style="background:#cfc">page <b style="color:red">4</b></mark>, <time style="color:lime">now</time></p>`, ""},
		"white on a highlight":      {`<p>See <span style="background:#1f3864;color:#fff">page 4</span></p>`, "See page 4 [page 4: #ffffff on #1f3864]"},
		"black is nothing":          {`<p style="color:black">Text</p>`, "Text"},
		"black on a colour":         {`<p style="color:#000;background:#ffffcc">Text</p>`, "Text {#000000 on #ffffcc}"},
		"white is the sheet":        {`<div style="background:#fff"><p>Text</p></div>`, "Text"},
		"a box around it":           {`<div style="background:#ffe"><p>Text</p></div>`, "Text {on #ffffee}"},
		"white on a coloured box":   {`<div style="background:#ffe"><p style="background:white">Text</p></div>`, "Text {on #ffffff}"},
		"a see-through box":         {`<p style="color:#fff;background:rgba(0,0,0,.5)">Text</p>`, "Text"},
		"a picture behind it":       {`<p style="color:#eef;background:#000 url(sky.png)">Text</p>`, "Text"},
		"white on a picture":        {`<div style="background:url(a.png)"><p style="background:#fff">Text</p></div>`, "Text {on #ffffff}"},
		"a gradient behind it":      {`<p style="color:#eef;background-image:linear-gradient(red, blue)">Text</p>`, "Text"},
		"the picture is taken away": {`<p style="background:#ffe url(a.png);background-image:none">Text</p>`, "Text {on #ffffee}"},
		"a colour nobody can tell":  {`<p style="color:var(--ink)">Text</p>`, "Text"},
		"hidden in the colour":      {`<p style="color:transparent">Text</p>`, "Text"},
		"the size of a line":        {`<p style="font:italic 9pt/1.4 Georgia, serif">Text</p>`, "Text {small}"},
		"small in small":            {`<p>A <small>b <small>c</small></small></p>`, "A b c [b : small] [c: x-small]"},
		"a heading has its size":    {`<h2 style="font-size:40px;color:#2f6b9a">Head <span style="font-size:20px">line</span></h2>`, "Head line {#2f6b9a} [line: x-small]"},
		"a link has its colour":     {`<p>See <a href="x" style="color:#06c">page 4</a></p>`, "See page 4"},
		"a button":                  {`<p>Go: <a href="x" style="color:#fff;background:#06c">Open</a></p>`, "Go: Open [Open: #ffffff on #0066cc]"},
		"code":                      {`<p>Run <code style="color:#d63384;font-size:80%">up</code></p>`, "Run up"},
		"a drop of a script":        {`<p style="color:red;background:url(javascript:alert(1))">Text</p>`, "Text"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.want == "" {
				// The tree reader begins a text of its own with these elements.
				got := looktest.Lines(testutil.FilterBlocks(readPage(t, tc.body+plenty, true)))
				assert.Equal(t, "See page 4, now [page : on #ccffcc] [4: #ff0000 on #ccffcc] [now: #00ff00]", got[0])
				return
			}
			got := looksBothWays(t, "<html><body>"+tc.body+plenty+"</body></html>")
			require.Len(t, got, 2)
			assert.Equal(t, tc.want, got[0])
		})
	}
}

func TestAppearance_Alignment(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"attribute":                         {`<p align="right">Text</p>`, "Text {end}"},
		"style":                             {`<p style="text-align:justify">Text</p>`, "Text {justify}"},
		"style over attribute":              {`<p align="right" style="text-align:center">Text</p>`, "Text {center}"},
		"the box around it":                 {`<div style="text-align:center"><p>Text</p></div>`, "Text {center}"},
		"left is the start":                 {`<p align="left">Text</p>`, "Text"},
		"left where text runs to the left":  {`<div dir="rtl"><p align="left">Text</p></div>`, "Text {end}"},
		"right where text runs to the left": {`<p style="direction:rtl;text-align:right">Text</p>`, "Text"},
		"center":                            {`<center><p>Text</p></center>`, "Text {center}"},
		"center around a table":             {`<center><table><tr><td>Text</td></tr></table></center>`, "Text"},
		"a style around a table":            {`<div style="text-align:center"><table><tr><td>Text</td></tr></table></div>`, "Text {center}"},
		"a row":                             {`<table><tr align="center"><td>Text</td></tr></table>`, "Text {center}"},
	} {
		t.Run(name, func(t *testing.T) {
			got := looksBothWays(t, tc.body)
			require.Len(t, got, 1)
			assert.Equal(t, tc.want, got[0])
		})
	}
}

// The order in which HTML lets one thing win over another.
func TestAppearance_WhatWins(t *testing.T) {
	for name, tc := range map[string]struct{ styles, body, want string }{
		"a rule over the attribute":            {`font{color:green}`, `<p><font color="red">T</font></p>`, "T {#008000}"},
		"the element over a rule":              {`p{color:green}`, `<p style="color:red">T</p>`, "T {#ff0000}"},
		"an important rule over the element":   {`p{color:green !important}`, `<p style="color:red">T</p>`, "T {#008000}"},
		"the important element over that":      {`p{color:green!important}`, `<p style="color:red ! important">T</p>`, "T {#ff0000}"},
		"the element over what it inherits":    {`div{color:green!important}`, `<div><p style="color:red">T</p></div>`, "T {#ff0000}"},
		"a class over a tag":                   {`.a{color:red} p{color:green}`, `<p class="b a">T</p>`, "T {#ff0000}"},
		"an id over classes":                   {`#x{color:red} p.a.b{color:green}`, `<p class="a b" id="x">T</p>`, "T {#ff0000}"},
		"the later of two alike":               {`p{color:green} p{color:red}`, `<p>T</p>`, "T {#ff0000}"},
		"a rule from the second sheet":         {`p{color:green}</style><style>p{color:red}`, `<p>T</p>`, "T {#ff0000}"},
		"inside, however deep":                 {`.a p{color:red}`, `<div class="a"><div><p>T</p></div></div>`, "T {#ff0000}"},
		"a child, and this is none":            {`.a > p{color:red}`, `<div class="a"><div><p>T</p></div></div>`, "T"},
		"a child further out, too":             {`.a > div p{color:red}`, `<div class="a"><div><div><p>T</p></div></div></div>`, "T {#ff0000}"},
		"a list of selectors":                  {`h1, .a , p{color:red}`, `<p>T</p>`, "T {#ff0000}"},
		"every element is the whole page":      {`*{color:red}`, `<p>T</p>`, "T"},
		"the state of an element":              {`p:hover{color:red} p[x]{color:red} b+p{color:red} p::first-line{color:red}`, `<p x="1">T</p>`, "T"},
		"a narrow screen, paper and a theme":   {`@media (max-width:600px){p{color:red}} @media print{p{color:red}} @media (prefers-color-scheme:dark){p{color:red}}`, `<p>T</p>`, "T"},
		"a screen":                             {`@media screen{p{color:red}}`, `<p>T</p>`, "T {#ff0000}"},
		"what follows a group of rules":        {`@font-face{font-family:"a}b"} @media print{a{b:c} d{e:f}} p{color:red}`, `<p>T</p>`, "T {#ff0000}"},
		"a comment and an old page's marks":    {"<!-- /* p{color:green} */ p{color:red} -->", `<p>T</p>`, "T {#ff0000}"},
		"a rule in a rule":                     {`p{color:red;b{color:green}}`, `<p>T</p>`, "T {#ff0000}"},
		"a value that is none":                 {`p{color:red;color:12px}`, `<p>T</p>`, "T {#ff0000}"},
		"a colour of the page's own":           {`:root{--a:red} p{color:var(--a)}`, `<p>T</p>`, "T"},
		"what is inherited, on request":        {`p{color:red} p b{color:inherit} p i{color:initial}`, `<p>a <b>b</b><i> c</i></p>`, "a b c [a b: #ff0000]"},
		"sizes against the page":               {`html{font-size:62.5%} body{font-size:1.6rem} .a{font-size:2.4rem} .b{font-size:.5em}`, `<p class="a">T <span class="b">b</span></p>`, "T b [T : x-large] [b: small]"},
		"Word's own style names":               {"<!--\n p.MsoNormal, li.MsoNormal {mso-style-parent:\"\"; font-size:11.0pt;}\n span.Red {mso-style-name:Red; color:#C00000;}\n-->", `<p class=MsoNormal>T <span class=Red>red</span></p>`, "T red [red: #c00000]"},
		"a sheet for something else":           {`p{}</style><style media="print">p{color:red}`, `<p>T</p>`, "T"},
		"a class of HTML is no pattern":        {`.a{color:red}`, `<p class="ab">T</p>`, "T"},
		"a background over the one around it":  {`div{background:#ffe} .b{background-color:#eef}`, `<div><p class="b">T</p></div>`, "T {on #eeeeff}"},
		"a background is not inherited":        {`p{background:#ffe}`, `<p>T <b>b</b></p>`, "T b {on #ffffee}"},
		"no background over the one around it": {`div{background:#ffe} p{background:none}`, `<div><p>T</p></div>`, "T {on #ffffee}"},
	} {
		t.Run(name, func(t *testing.T) {
			got := looksBothWays(t, "<html><head><style>"+tc.styles+"</style></head><body>"+tc.body+
				"<address>"+plenty[3:200]+"</address></body></html>")
			require.NotEmpty(t, got)
			assert.Equal(t, tc.want, got[0])
		})
	}
}

// What the whole page has says nothing about one text of it.
func TestAppearance_Page(t *testing.T) {
	words := strings.TrimSpace(strings.Repeat("Words of the page. ", 10))
	for name, tc := range map[string]struct {
		page string
		want []string
	}{
		"the colours of the page": {
			`<body style="color:#e2e8f0;background:#0f172a;font-size:20px"><p>` + words + `</p><p style="color:#fc0">Note</p><p style="font-size:14px">Small</p>`,
			[]string{words, "Note {#ffcc00}", "Small {x-small}"},
		},
		"the attributes of the page": {
			`<body text="#003300" bgcolor="#ffffee"><p>` + words + `</p><table bgcolor="#ffffee"><tr><td>Cell</td></tr></table>`,
			[]string{words, "Cell"},
		},
		"a message states them on every cell": {
			`<body bgcolor="#f4f4f4"><table width="600" bgcolor="#ffffff"><tr><td style="font-size:14px;color:#333333">` + words + `</td></tr>` +
				`<tr><td style="font-size:14px;color:#333333">Hello</td></tr><tr><td style="font-size:11px;color:#999999">Unsubscribe</td></tr></table>`,
			[]string{words, "Hello", "Unsubscribe {#999999 small}"},
		},
		"more than half of it is large": {
			`<body style="font-size:15px"><p style="font-size:1.2em">` + words[:75] + `</p><table><tr><td>` + words[:37] + `</td></tr></table>`,
			[]string{words[:75] + " {large}", words[:37]},
		},
		"most of it in a colour": {
			`<p style="color:#c00000">` + words + `</p><p>Note</p>`,
			[]string{words + " {#c00000}", "Note"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, looksBothWays(t, tc.page))
		})
	}
}

func TestAppearance_Cells(t *testing.T) {
	for name, tc := range map[string]struct {
		page string
		want []string
	}{
		"attributes and styles": {
			`<table><tr bgcolor="navy"><th style="color:white">Door</th><th></th></tr><tr><td bgcolor="#FFC000">West</td><td style="background:#eee"></td></tr></table>`,
			[]string{"Door {#ffffff cell #000080}", "West {cell #ffc000} blank 1,2+1 #000080 blank 2,2+1 #eeeeee"},
		},
		"the table, its parts and a rule for some rows": {
			`<style>table{background:#ddd} .odd td{background:#ffe}</style><table><tbody><tr class="odd"><td>a</td></tr><tr><td>b</td></tr></tbody></table>`,
			[]string{"a {cell #ffffee}", "b {cell #dddddd}"},
		},
		"a paragraph in a cell": {
			`<table><tr><td bgcolor="#ffffcc"><p>a</p><p style="background:#fff">b</p></td></tr></table>`,
			[]string{"a {cell #ffffcc}", "b {on #ffffff cell #ffffcc}"},
		},
		"a cell nobody can tell the colour of": {
			`<table><tr><td background="wood.png"><font color="#eeeeff">a</font></td><td style="background:linear-gradient(#000,#111);color:#fff">b</td></tr></table>`,
			[]string{"a", "b"},
		},
		"empty cells side by side": {
			`<table><tr><td>a</td><td bgcolor=yellow><td bgcolor=yellow></td><td bgcolor=red></td><tr><td>b</table>`,
			[]string{"a", "b blank 1,2+2 #ffff00 blank 1,4+1 #ff0000"},
		},
		"an empty cell over three rows": {
			`<table><tr><td>a</td><td rowspan=3 bgcolor=yellow></td></tr><tr><td>b</td></tr><tr><td>c</td></tr></table>`,
			[]string{"a", "b blank 1,2+1 #ffff00 blank 2,2+1 #ffff00", "c blank 3,2+1 #ffff00"},
		},
		"a table in a cell": {
			`<table><tr><td bgcolor=yellow><table><tr><td>a</td><td bgcolor=red></td></tr></table></td><td>b</td></tr></table>`,
			[]string{"a {cell #ffff00} blank 1,2+1 #ff0000", "b"},
		},
		"the picture of a cell": {
			`<table><tr><td bgcolor=yellow><img src="a.png" alt="A gate"></td></tr></table>`,
			[]string{"A gate {cell #ffff00}"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := looksBothWays(t, tc.page)
			var text []string
			for _, line := range got {
				if line != "" && line[0] != ' ' {
					text = append(text, line)
				}
			}
			assert.Equal(t, tc.want, text)
		})
	}
}

// End tags that HTML lets a page leave out, and ones that are in the wrong
// place, do not carry a colour on.
func TestAppearance_TagsLeftOut(t *testing.T) {
	for name, tc := range map[string]struct {
		page string
		want []string
	}{
		"items":            {`<ul><li style="color:red"><p>a</p><li><p>b</p></ul><p>c</p>`, []string{"a {#ff0000}", "b", "c"}},
		"items in items":   {`<ul><li style="color:red"><p>a</p><ul><li><p>b</p></ul><li><p>c</p></ul>`, []string{"a {#ff0000}", "b {#ff0000}", "c"}},
		"cells and rows":   {`<table><tr style="color:red"><td><p>a</p><td><p>b</p><tr><td><p>c</p></table><p>d</p>`, []string{"a {#ff0000}", "b {#ff0000}", "c", "d"}},
		"paragraphs":       {`<table><tr><td bgcolor=yellow><p>a</td><td><p>b</td></tr><tr><td><p>c</table>`, []string{"a {cell #ffff00}", "b", "c"}},
		"an end too many":  {`<div style="color:red"><table><tr><td></div><p>a</p></td></tr></table><p>b</p></div><p>c</p>`, []string{"a {#ff0000}", "b {#ff0000}", "c"}},
		"a closed element": {`<div style="color:red"/><p>a</p></div><p>b</p>`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.want == nil {
				// A page of HTML and one of XHTML mean two things by it.
				readPage(t, tc.page, true)
				return
			}
			assert.Equal(t, tc.want, looksBothWays(t, tc.page))
		})
	}
}

// The style sheets a page links to are read where the reader was given them.
func TestAppearance_LinkedStyleSheets(t *testing.T) {
	page := `<html><head><link rel="stylesheet" href="book.css"><link rel="alternate stylesheet" href="night.css">` +
		`<link rel="stylesheet" media="print" href="paper.css"><link rel="stylesheet" href="gone.css"></head><body><p class="note">Text</p></body></html>`
	for _, tags := range []bool{false, true} {
		var asked []string
		r := htmlfmt.NewReader()
		r.SetStyleSheets(func(href string) *css.Sheet {
			asked = append(asked, href)
			if href == "gone.css" {
				return nil
			}
			return css.Parse(".note{color:red}", new(css.Budget))
		}, new(css.Budget))
		if tags {
			r.SetSkeletonStore(format.NewMemorySkeletonStore())
		}
		require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(page, model.LocaleEnglish)))
		got := looktest.Lines(testutil.FilterBlocks(testutil.CollectParts(t, r.Read(t.Context()))))
		assert.Equal(t, []string{"Text {#ff0000}"}, got)
		assert.Equal(t, []string{"book.css", "gone.css"}, asked)
	}
	assert.Equal(t, []string{"Text"}, looksBothWays(t, page))
}

// A page with colours goes back byte for byte, two reads of it give the same
// looks, and neither a key nor a revision knows about them.
func TestAppearance_WrittenBack(t *testing.T) {
	page := `<html><head><meta charset="utf-8"><style>td.a{background:#ffe}</style></head><body><p align=right>Pay <font color="RED">now</font></p>` +
		"\n<table><tr><td class=a>One</td><td class=a></td></tr></table></body></html>"
	assertRoundtripPreserved(t, page)
	first, second := looksBothWays(t, page), looksBothWays(t, page)
	assert.Equal(t, first, second)

	plain := strings.NewReplacer("align=right", "align=left", "RED", "???", "#ffe", "#fff").Replace(page)
	with, without := testutil.FilterBlocks(readPage(t, page, true)), testutil.FilterBlocks(readPage(t, plain, true))
	require.Len(t, without, len(with))
	for i, b := range with {
		assert.Equal(t, model.ComputeIdentity(without[i]).ContentHash, model.ComputeIdentity(b).ContentHash)
		assert.Equal(t, model.ComputeIdentity(without[i]).ContextHash, model.ComputeIdentity(b).ContextHash)
	}
	assert.NotEqual(t, model.ComputeLayoutHash(without[0]), model.ComputeLayoutHash(with[0]))
}

// A page can leave open whatever it likes. Each element that is open has a style,
// and an end tag looks for its start among them, so there is a limit to both.
func TestAppearance_LeftOpen(t *testing.T) {
	const red = `<p style="color:red">Text</p>`
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"some elements": {red + strings.Repeat("<form>", 500) + red, []string{"Text {#ff0000}", "Text {#ff0000}"}},
		"too many":      {red + strings.Repeat("<form>", 600) + red, []string{"Text", "Text"}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, append(tc.want, strings.TrimSuffix(strings.TrimPrefix(plenty, "<p>"), "</p>")), looksBothWays(t, tc.body+plenty))
		})
	}

	// Each item is a text of its own, and the first one ends the paragraph.
	items := []string{}
	for range 5 {
		items = append(items, "x {#ff0000}")
	}
	list := `<p align="center">` + strings.Repeat(`<li style="color:red">x`, 5) + "</li>"
	assert.Equal(t, append(items, strings.TrimSuffix(strings.TrimPrefix(plenty, "<p>"), "</p>")), looksBothWays(t, list+plenty))

	// A block in a heading is a part of its text for the tokenizer reader.
	inOneText := func(n int) string {
		page := `<h1 align="center">` + strings.Repeat(`<li style="color:red">x`, n) + strings.Repeat("</dt>y", n) + "</h1>" + plenty
		return looktest.Lines(testutil.FilterBlocks(readPage(t, page, true)))[0]
	}
	assert.Equal(t, strings.Repeat("x", 500)+strings.Repeat("y", 500)+" {center #ff0000}", inOneText(500))
	assert.Equal(t, strings.Repeat("x", 600)+strings.Repeat("y", 600)+" {center}", inOneText(600))
}
