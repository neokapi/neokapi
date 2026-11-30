package epub_test

import (
	"archive/zip"
	"bytes"
	"io"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/epub"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeNativeChapter reads the inline EPUB without the HTML sub-format, so
// the reader's own XHTML walk reads its spine item, hands every block to
// edit, and writes the book with the writer's locale set to locale. It
// returns the blocks and the written chapter.
func writeNativeChapter(t *testing.T, locale model.LocaleID, edit func(*model.Block)) ([]*model.Block, string) {
	t.Helper()
	ctx := t.Context()
	data := makeInlineEPUB(t)
	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	reader := epub.NewReader()
	reader.SetSkeletonStore(store)
	require.NoError(t, reader.Open(ctx, rawDocFromBytes(data, model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(ctx))
	require.NoError(t, reader.Close())
	var blocks []*model.Block
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok {
			blocks = append(blocks, b)
			if edit != nil {
				edit(b)
			}
		}
	}

	var buf bytes.Buffer
	writer := epub.NewWriter()
	writer.SetOriginalContent(data)
	writer.SetSkeletonStore(store)
	writer.SetLocale(locale)
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	for _, f := range zr.File {
		if f.Name == "OEBPS/chapter1.xhtml" {
			rc, err := f.Open()
			require.NoError(t, err)
			out, err := io.ReadAll(rc)
			require.NoError(t, err)
			require.NoError(t, rc.Close())
			return blocks, string(out)
		}
	}
	t.Fatal("OEBPS/chapter1.xhtml is missing from the written EPUB")
	return nil, ""
}

// Read without the HTML reader, a paragraph's inline elements are codes in
// its runs, so an unedited write puts each where the text has it (#3948).
func TestNativeInlineMarkupStaysInPlace(t *testing.T) {
	blocks, out := writeNativeChapter(t, "", nil)
	assert.Equal(t, inlineChapter, out, "an unedited write gives the chapter back")

	var para *model.Block
	for _, b := range blocks {
		if b.SourceText() == "We utilize the finest ingredients daily." {
			para = b
		}
	}
	require.NotNil(t, para)
	assert.Equal(t, `We utilize the <b>finest</b> <a href="https://example.com/utilize">ingredients</a> daily.`,
		model.RenderRunsWithData(para.SourceRuns()))
	assert.True(t, model.RunsHaveInlineCodes(para.SourceRuns()))
}

// A translation that keeps the codes writes them where it puts them.
func TestNativeInlineMarkupFollowsATranslation(t *testing.T) {
	fr := model.LocaleID("fr")
	_, out := writeNativeChapter(t, fr, func(b *model.Block) {
		runs := b.SourceRuns()
		if b.SourceText() != "We utilize the finest ingredients daily." {
			return
		}
		// We utilize the [b]finest[/b] [a]ingredients[/a] daily.
		require.Len(t, runs, 9)
		b.SetTargetRuns(fr, []model.Run{
			model.TextR("Nous utilisons les "), runs[5], model.TextR("ingrédients"), runs[7],
			model.TextR(" les "), runs[1], model.TextR("meilleurs & frais"), runs[3], model.TextR("."),
		})
	})
	assert.Contains(t, out, `<p>Nous utilisons les <a href="https://example.com/utilize">ingrédients</a> les <b>meilleurs &amp; frais</b>.</p>`)
}
