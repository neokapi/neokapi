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

// writeNativeHeading reads the inline EPUB without the HTML sub-format, so
// its spine item is written from the skeleton, gives the heading a
// translation and writes the book. It returns the written chapter and the
// writer's error.
func writeNativeHeading(t *testing.T, target []model.Run) (string, error) {
	t.Helper()
	ctx := t.Context()
	data := makeInlineEPUB(t)
	fr := model.LocaleID("fr")

	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	reader := epub.NewReader()
	reader.SetSkeletonStore(store)
	require.NoError(t, reader.Open(ctx, rawDocFromBytes(data, model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(ctx))
	require.NoError(t, reader.Close())
	set := false
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && b.SourceText() == "Why we utilize fresh produce" {
			b.SetTargetRuns(fr, target)
			set = true
		}
	}
	require.True(t, set, "the heading block was read")

	var buf bytes.Buffer
	writer := epub.NewWriter()
	writer.SetOriginalContent(data)
	writer.SetSkeletonStore(store)
	writer.SetLocale(fr)
	require.NoError(t, writer.SetOutputWriter(&buf))
	werr := writer.Write(ctx, testutil.PartsToChannel(parts))
	_ = writer.Close()
	if werr != nil {
		return "", werr
	}

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	for _, f := range zr.File {
		if f.Name != "OEBPS/chapter1.xhtml" {
			continue
		}
		rc, err := f.Open()
		require.NoError(t, err)
		out, err := io.ReadAll(rc)
		require.NoError(t, rc.Close())
		require.NoError(t, err)
		return string(out), nil
	}
	t.Fatal("OEBPS/chapter1.xhtml is missing from the written EPUB")
	return "", nil
}

// The text of a translation is escaped for XHTML, so markup spelled in it
// is written as characters (#3913).
func TestNativeSkeletonWriteEscapesText(t *testing.T) {
	out, err := writeNativeHeading(t, []model.Run{model.TextR(`Des produits <script>alert(1)</script> & sains`)})
	require.NoError(t, err)
	assert.Contains(t, out, "<h1>Des produits &lt;script&gt;alert(1)&lt;/script&gt; &amp; sains</h1>")
	assert.NotContains(t, out, "<script>")
}

// An inline code is written only with the bytes the book held for it. A
// translation's code that the source does not hold is refused by name, and
// nothing is written (#3913).
func TestNativeSkeletonWriteRefusesACodeTheSourceDoesNotHold(t *testing.T) {
	_, err := writeNativeHeading(t, []model.Run{
		model.TextR("Des produits "),
		model.PhR(model.PlaceholderRun{ID: "1", Type: "x", Data: `<script>alert(1)</script>`}),
	})
	require.Error(t, err)
	r, ok := format.AsBlockRefusal(err)
	require.True(t, ok, "a refusal of the block, got %v", err)
	assert.Equal(t, model.LocaleID("fr"), r.Locale)
	assert.Contains(t, r.Reason.Error(), "ph:1")
}
