package html_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	htmlfmt "github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An attribute value's line endings are the document's own bytes. The HTML
// tokenizer reads a CRLF in a value as LF, so an unedited write replays the
// value as the file held it (#3945).
func TestUneditedAttributeKeepsItsCRLF(t *testing.T) {
	for name, input := range map[string]string{
		"standalone img": "<html><body>\r\n<img src=\"a.png\" alt=\"Alt text over\r\n two lines\">\r\n</body></html>\r\n",
		"inline img":     "<html><body><p>See <img src=\"a.png\" alt=\"one\r\ntwo\"> here.</p></body></html>",
		"title":          "<html><body><p title=\"a\r\nb\">Text</p></body></html>",
		"lone CR":        "<html><body><img alt=\"a\rb\"></body></html>",
		"entity":         "<html><body><img alt=\"caf&eacute; &amp; b\"><p>x <img alt=\"caf&eacute;\"> y</p></body></html>",
	} {
		t.Run(name, func(t *testing.T) {
			store := format.NewMemorySkeletonStore()
			reader := htmlfmt.NewReader()
			reader.SetSkeletonStore(store)
			require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(input, model.LocaleEnglish)))
			parts := testutil.CollectParts(t, reader.Read(t.Context()))
			require.NoError(t, reader.Close())

			writer := htmlfmt.NewWriter()
			writer.SetSkeletonStore(store)
			var buf bytes.Buffer
			require.NoError(t, writer.SetOutputWriter(&buf))
			require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
			require.NoError(t, writer.Close())
			assert.Equal(t, input, buf.String())
		})
	}
}

// A translated value is written as the translation, never as the source's
// bytes.
func TestTranslatedAttributeIsNotReplayed(t *testing.T) {
	input := "<html><body><img alt=\"caf&eacute;\r\nx\"><p>See <img alt=\"a&amp;b\"> here.</p></body></html>"
	store := format.NewMemorySkeletonStore()
	reader := htmlfmt.NewReader()
	reader.SetSkeletonStore(store)
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(input, model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(t.Context()))
	require.NoError(t, reader.Close())
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && b.IsReferent {
			b.SetTargetRuns(model.LocaleFrench, []model.Run{{Text: &model.TextRun{Text: "T " + b.ID}}})
		}
	}
	writer := htmlfmt.NewWriter()
	writer.SetSkeletonStore(store)
	writer.SetLocale(model.LocaleFrench)
	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	out := buf.String()
	assert.NotContains(t, out, "caf&eacute;")
	assert.NotContains(t, out, "a&amp;b")
	assert.Regexp(t, `<img alt="T [^"]+">`, out)
	assert.Regexp(t, `See <img alt="T [^"]+"> here`, out)
}

// An edited value whose bytes the reader recorded is written inside the
// quotes the source gave it.
func TestEditedAttributeKeepsItsQuotes(t *testing.T) {
	data, err := os.ReadFile("../testdata/kept/edges-crlf.html")
	require.NoError(t, err)
	store := format.NewMemorySkeletonStore()
	reader := htmlfmt.NewReader()
	reader.SetSkeletonStore(store)
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(string(data), model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(t.Context()))
	require.NoError(t, reader.Close())
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && b.IsReferent {
			b.EditSourceRuns(append(b.SourceRuns(), model.TextR(` "x"`)))
		}
	}
	writer := htmlfmt.NewWriter()
	writer.SetSkeletonStore(store)
	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	assert.Contains(t, buf.String(), "<img src=\"a.png\" alt=\"Alt text over\n two lines &quot;x&quot;\">\r\n")
}
