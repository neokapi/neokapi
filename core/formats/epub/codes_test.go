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

// A spine item read without the HTML sub-format is written from the
// skeleton, a block's text at each reference. A translation that holds inline
// codes, as one from another format can, keeps them: each code writes its data
// and the text between them is escaped (#3913).
func TestNativeSkeletonWriteKeepsInlineCodesOfATarget(t *testing.T) {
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
			b.SetTargetRuns(fr, []model.Run{
				model.TextR("Des produits "),
				model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt", Data: "<b>"}),
				model.TextR("frais"),
				model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt", Data: "</b>"}),
				model.TextR(" & sains"),
			})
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
	require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())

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
		assert.Contains(t, string(out), "<h1>Des produits <b>frais</b> &amp; sains</h1>")
		return
	}
	t.Fatal("OEBPS/chapter1.xhtml is missing from the written EPUB")
}
