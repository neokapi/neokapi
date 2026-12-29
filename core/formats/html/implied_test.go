package html_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// Pages that leave out end tags, beside the same page with all of them. Both have
// the same texts under the same names.
var leftOut = []struct{ name, page, whole string }{
	{"items", "<ul><li>One<li>Two</ul><p>After</p>", "<ul><li>One</li><li>Two</li></ul><p>After</p>"},
	{"items on lines", "<ul>\n<li>One\n<li>Two\n</ul>\n<p>After</p>", "<ul>\n<li>One\n</li><li>Two\n</li></ul>\n<p>After</p>"},
	{"a paragraph in an item", "<ul><li>One<li><p>Two</ul><p>After", "<ul><li>One</li><li><p>Two</p></li></ul><p>After</p>"},
	{"a list in an item", "<ul><li>One<ul><li>In<li>Two</ul><li>Three</ul>After", "<ul><li>One<ul><li>In</li><li>Two</li></ul></li><li>Three</li></ul>After"},
	{"items with no list", "<li>One<li>Two", "<li>One</li><li>Two</li>"},
	{"items in a box", "<div><li>One<li>Two</div><p>After</p>", "<div><li>One</li><li>Two</li></div><p>After</p>"},
	{"a link in an item", `<ul><li><a href="/a">One</a> more<li>Two</ul>`, `<ul><li><a href="/a">One</a> more</li><li>Two</li></ul>`},
	{"terms", "<dl><dt>T<dd>D<dt>U<dd>E</dl><p>After</p>", "<dl><dt>T</dt><dd>D</dd><dt>U</dt><dd>E</dd></dl><p>After</p>"},
	{"terms with paragraphs", "<dl><dt>T<dd><p>D<p>E</dl><p>After</p>", "<dl><dt>T</dt><dd><p>D</p><p>E</p></dd></dl><p>After</p>"},
	{"cells and rows", "<table><tr><th>A<th>B<tr><td>C<td>D</table><p>After</p>", "<table><tr><th>A</th><th>B</th></tr><tr><td>C</td><td>D</td></tr></table><p>After</p>"},
	{"sections", "<table><thead><tr><th>H<tbody><tr><td>A<tfoot><tr><td>F</table>After", "<table><thead><tr><th>H</th></tr></thead><tbody><tr><td>A</td></tr></tbody><tfoot><tr><td>F</td></tr></tfoot></table>After"},
	{"a caption", "<table><caption>Cap<tr><td>A</table>After", "<table><caption>Cap</caption><tr><td>A</td></tr></table>After"},
	{"columns", "<table><colgroup><col><tr><td>A<p>B<td>C</table><p>After</p>", "<table><colgroup><col></colgroup><tr><td>A<p>B</p></td><td>C</td></tr></table><p>After</p>"},
	{"a table in a cell", "<table><tr><td>A<table><tr><td>In<td>Two</table>Rest<td>B</table>After", "<table><tr><td>A<table><tr><td>In</td><td>Two</td></tr></table>Rest</td><td>B</td></tr></table>After"},
	{"paragraphs", "<div><p>One<p>Two</div><p>Three", "<div><p>One</p><p>Two</p></div><p>Three</p>"},
	{"boxes around", "<div><section><p>One</section>Two</div>Three", "<div><section><p>One</p></section>Two</div>Three"},
	{"a form", "<form><p>One</form>Two", "<form><p>One</p></form>Two"},
	{"a fold", "<details><summary>S</summary><p>One</details>Two", "<details><summary>S</summary><p>One</p></details>Two"},
	{"the end of the page", "<html><body><div><p>One</body></html>", "<html><body><div><p>One</p></div></body></html>"},
	{"choices", "<select><option>A<option>B</select><p>After</p>", "<select><option>A</option><option>B</option></select><p>After</p>"},
	{"groups of choices", "<select><optgroup label=G><option>A<optgroup label=H><option>B</select><p>After</p>", "<select><optgroup label=G><option>A</option></optgroup><optgroup label=H><option>B</option></optgroup></select><p>After</p>"},
	{"readings", "<ruby>k<rt>one<rt>two</ruby><p>After", "<ruby>k<rt>one</rt><rt>two</rt></ruby><p>After</p>"},
	{"an item not for translation", "<ul><li translate=no>Code<li>Two</ul><p>After</p>", "<ul><li translate=no>Code</li><li>Two</li></ul><p>After</p>"},
	{"a cell not for translation", "<table><tr><td translate=no>Code<td>Two</table><p>After</p>", "<table><tr><td translate=no>Code</td><td>Two</td></tr></table><p>After</p>"},
	{"a paragraph not for translation", "<p translate=no>Code<p>Two<div>After</div>", "<p translate=no>Code</p><p>Two</p><div>After</div>"},
	{"a box not for translation", "<div translate=no>Code<p>x</div><p>After</p>", "<div translate=no>Code<p>x</p></div><p>After</p>"},
	{"another heading's end", "<h1>One</h2><p>Two</p>", "<h1>One</h1><p>Two</p>"},
}

// onOneLine takes out the line ends. An edited text loses the ones at its edges.
func onOneLine(page string) string { return strings.ReplaceAll(page, "\n", "") }

func namedTexts(parts []*model.Part) []string {
	var out []string
	for _, b := range testutil.FilterBlocks(parts) {
		out = append(out, b.Name+": "+model.RenderRunsWithData(b.SourceRuns()))
	}
	return out
}

func TestLeftOutEndTags(t *testing.T) {
	for _, tc := range leftOut {
		t.Run(tc.name, func(t *testing.T) {
			parts, store := lossRead(t, tc.page, true)
			whole, _ := lossRead(t, tc.whole, true)
			assert.Equal(t, namedTexts(whole), namedTexts(parts), "as with the end tags")

			tree, _ := lossRead(t, tc.page, false)
			assert.Equal(t, renderedBlocks(tree), renderedBlocks(parts), "as in the tree")

			assert.Equal(t, tc.page, lossWrite(t, tc.page, parts, store, false), "unedited")
			parts, store = lossRead(t, tc.page, true)
			got := lossWrite(t, tc.page, parts, store, true)
			assert.Equal(t, strings.ToLower(onOneLine(tc.page)), strings.ToLower(onOneLine(got)), "an edit adds no end tag")
			assert.NotEqual(t, tc.page, got)
		})
	}
}

// An end tag closes nothing that it doesn't reach, and the text goes on.
func TestStrayEndTags(t *testing.T) {
	for page, want := range map[string][]string{
		"<ul><li>One</p> more<li>Two</ul>":                {"ul/li: One</p> more", "ul/li#2: Two"},
		"<p>One</div> two</p><p>After</p>":                {"p: One</div> two", "p#2: After"},
		"<p>One</li> two</p><p>After</p>":                 {"p: One</li> two", "p#2: After"},
		"<table><tr><td>One</li> two<td>B</table>":        {"table/tr/td: One</li> two", "table/tr/td#2: B"},
		"<ul><li><table><tr><td>A</li><td>B</table></ul>": {"ul/li/table/tr/td: A</li>", "ul/li/table/tr/td#2: B"},
		// A block in an inline element is named as if the element around both had ended.
		"<div><b><p>One</b> two</p>x</div><p>After</p>":   {"div: <b>", "p: One</b> two", "text(): x", "p#2: After"},
		"<ul><li><a href=/a><h3>One</h3></a><li>Two</ul>": {"ul/li: <a href=/a>", "ul/h3: One", "ul/li#2: Two"},
	} {
		parts, store := lossRead(t, page, true)
		assert.Equal(t, want, namedTexts(parts), page)
		assert.Equal(t, page, lossWrite(t, page, parts, store, false))
	}
}

// A page can leave out the end tag of every item and every row. The names stay as
// short as they are with them.
func TestLeftOutEndTags_ManyOfThem(t *testing.T) {
	const n = 3000
	for name, tc := range map[string]struct{ start, each, end, last string }{
		"items":      {"<ul>", "<li>x", "</ul>", fmt.Sprintf("ul/li#%d", n)},
		"terms":      {"<dl>", "<dt>x", "</dl>", fmt.Sprintf("dl/dt#%d", n)},
		"rows":       {"<table>", "<tr><td>x", "</table>", fmt.Sprintf("table/tr#%d/td", n)},
		"paragraphs": {"<div>", "<p>x", "</div>", fmt.Sprintf("div/p#%d", n)},
		"bold ones":  {"<ul>", "<li><b>x", "</ul>", fmt.Sprintf("ul/li#%d", n)},
	} {
		t.Run(name, func(t *testing.T) {
			parts, _ := lossRead(t, tc.start+strings.Repeat(tc.each, n)+tc.end+"<p>After</p>", true)
			blocks := testutil.FilterBlocks(parts)
			require.Len(t, blocks, n+1)
			assert.Equal(t, tc.last, blocks[n-1].Name)
			assert.Equal(t, "p", blocks[n].Name)
		})
	}
}

// White space in an element with no text is kept as it is.
func TestEmptyElementKeepsItsWhiteSpace(t *testing.T) {
	for _, page := range []string{"<p>\n</p><p>x</p>", "<table><tr><td><p>\n\n</td></tr></table>\n", "<ul><li>\n<li>x\n</ul>", "<p id=a>\n</p>"} {
		parts, store := lossRead(t, page, true)
		assert.Equal(t, page, lossWrite(t, page, parts, store, false))
	}
}

// A script fills an element such as <div id="root"></div>. It keeps its block,
// which gives its name and its id, and the block has nothing to translate.
func TestEmptyElementWithAnIDAsksForNoTranslation(t *testing.T) {
	const page = "<title>App</title><div id=\"root\"></div><p id=\"total\">\n</p><p id=\"note\">Thanks</p>"
	for name, skeleton := range map[string]bool{"token reader": true, "tree reader": false} {
		t.Run(name, func(t *testing.T) {
			parts, store := lossRead(t, page, skeleton)
			var asks, leaves []string
			for _, b := range testutil.FilterBlocks(parts) {
				if b.Translatable {
					asks = append(asks, b.SourceText())
				} else {
					leaves = append(leaves, b.Name)
				}
			}
			assert.Equal(t, []string{"App", "Thanks"}, asks)
			assert.Equal(t, []string{"root-id", "total-id"}, leaves)
			if skeleton {
				assert.Equal(t, page, lossWrite(t, page, parts, store, false))
			}
		})
	}
}
