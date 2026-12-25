package formats_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/formats/asciidoc"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// boldPara builds a paragraph block with "a <bold>b</bold>" inline content.
func boldPara(id string) *model.Block {
	b := model.NewBlock("", "")
	b.ID = id
	b.SetSemanticRole(model.RoleParagraph, 0)
	b.SetSourceRuns([]model.Run{
		{Text: &model.TextRun{Text: "a "}},
		{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold"}},
		{Text: &model.TextRun{Text: "b"}},
		{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold"}},
	})
	return b
}

func TestRenderBlockFragment_InlineAcrossFormats(t *testing.T) {
	b := boldPara("p1")

	html, ok := formats.RenderBlockFragment(b, "html")
	require.True(t, ok)
	assert.Equal(t, "<p>a <strong>b</strong></p>", html)

	md, ok := formats.RenderBlockFragment(b, "markdown")
	require.True(t, ok)
	assert.Equal(t, "a **b**", md)

	adoc, ok := formats.RenderBlockFragment(b, "asciidoc")
	require.True(t, ok)
	assert.Equal(t, "a *b*", adoc)
}

func TestRenderBlockFragment_Heading(t *testing.T) {
	h := model.NewBlock("h", "Title")
	h.SetSemanticRole(model.RoleHeading, 2)

	html, _ := formats.RenderBlockFragment(h, "html")
	assert.Equal(t, "<h2>Title</h2>", html)
	md, _ := formats.RenderBlockFragment(h, "markdown")
	assert.Equal(t, "## Title", md)
	adoc, _ := formats.RenderBlockFragment(h, "asciidoc")
	assert.Equal(t, "== Title", adoc)
}

func TestRenderBlockFragment_TableCell(t *testing.T) {
	c := model.NewBlock("c", "X")
	c.SetSemanticRole(model.RoleTableHeader, 0)
	html, _ := formats.RenderBlockFragment(c, "html")
	assert.Equal(t, "<th>X</th>", html)
	adoc, _ := formats.RenderBlockFragment(c, "asciidoc")
	assert.Equal(t, "| X", adoc)

	// A bar in the text is no end of the cell.
	c.SetSourceText("Yes | no")
	adoc, _ = formats.RenderBlockFragment(c, "asciidoc")
	assert.Equal(t, `| Yes \| no`, adoc)
	table := &projection.RenderNode{Role: model.RoleTable, Children: []*projection.RenderNode{
		{Role: projection.RoleTableRow, Children: []*projection.RenderNode{
			{Role: model.RoleTableCell, Runs: c.SourceRuns()}, {Role: model.RoleTableCell, Runs: []model.Run{{Text: &model.TextRun{Text: "Z"}}}},
		}},
	}}
	assert.Equal(t, "[cols=2]\n|===\n| Yes \\| no\n| Z\n|===", asciidoc.FragmentAsciidoc(table))
}

func TestRenderBlockFragment_Code(t *testing.T) {
	code := model.NewBlock("code", "fmt.Println(1)")
	code.SetSemanticRole(model.RoleCode, 0)
	code.SetCodeLanguage("go")
	html, _ := formats.RenderBlockFragment(code, "html")
	assert.Contains(t, html, `<pre><code class="language-go">fmt.Println(1)</code></pre>`)
	md, _ := formats.RenderBlockFragment(code, "markdown")
	assert.Equal(t, "```go\nfmt.Println(1)\n```", md)
}

func TestRenderBlockFragment_UnknownFormat(t *testing.T) {
	_, ok := formats.RenderBlockFragment(boldPara("p"), "pdf")
	assert.False(t, ok)
	assert.Equal(t, []string{"asciidoc", "html", "markdown"}, formats.BlockFragmentFormats())
}

// A placeholder with a display form and no equivalent text, such as a Word
// footnote reference, renders its display form in every format, so the
// marker stays in the sentence. A placeholder with neither renders nothing.
func TestRenderBlockFragment_PlaceholderDisplay(t *testing.T) {
	b := model.NewBlock("", "")
	b.ID = "p"
	b.SetSemanticRole(model.RoleParagraph, 0)
	b.SetSourceRuns([]model.Run{
		{Text: &model.TextRun{Text: "in the third quarter"}},
		{Ph: &model.PlaceholderRun{ID: "c3", Type: "struct:footnote", Data: `<w:footnoteReference w:id="1"/>`, Disp: "[1]"}},
		{Text: &model.TextRun{Text: ", see"}},
		{Ph: &model.PlaceholderRun{ID: "c4", Type: "struct:commentRange", Data: `<w:commentRangeStart/>`}},
		{Text: &model.TextRun{Text: " it."}},
	})

	html, ok := formats.RenderBlockFragment(b, "html")
	require.True(t, ok)
	assert.Equal(t, "<p>in the third quarter[1], see it.</p>", html)

	md, ok := formats.RenderBlockFragment(b, "markdown")
	require.True(t, ok)
	assert.Equal(t, "in the third quarter[1], see it.", md)

	adoc, ok := formats.RenderBlockFragment(b, "asciidoc")
	require.True(t, ok)
	assert.Equal(t, "in the third quarter[1], see it.", adoc)

	assert.Empty(t, b.SourceRuns()[1].Ph.Equiv, "the block keeps its runs")
}
