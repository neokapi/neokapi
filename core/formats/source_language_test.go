package formats_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/xliff"
	"github.com/neokapi/neokapi/core/formats/xliff2"
	"github.com/neokapi/neokapi/core/model"
)

// An XLIFF file built from blocks, with no document to write into, holds the
// source text as the source and states its language. Blocks that name no
// language are refused rather than written into a file that does not say.
func TestXLIFFBuiltFromBlocksStatesItsSourceLanguage(t *testing.T) {
	for name, tc := range map[string]struct {
		writer func() format.DataFormatWriter
		states string
	}{
		"xliff":  {func() format.DataFormatWriter { return xliff.NewWriter() }, `source-language="nb"`},
		"xliff2": {func() format.DataFormatWriter { return xliff2.NewWriter() }, `srcLang="nb"`},
	} {
		write := func(t *testing.T, parts ...*model.Part) (string, error) {
			t.Helper()
			var out bytes.Buffer
			w := tc.writer()
			w.SetLocale("fr")
			require.NoError(t, w.SetOutputWriter(&out))
			ch := make(chan *model.Part, len(parts))
			for _, p := range parts {
				ch <- p
			}
			close(ch)
			err := w.Write(t.Context(), ch)
			return out.String(), err
		}
		text := func(locale model.LocaleID) *model.Part {
			b := model.NewBlock("b1", "Hei")
			b.SourceLocale = locale
			b.SetTargetText("fr", "Bonjour")
			return &model.Part{Type: model.PartBlock, Resource: b}
		}
		layer := &model.Part{Type: model.PartLayerStart, Resource: &model.Layer{ID: "l", Name: "app.json", Locale: "nb"}}

		t.Run(name, func(t *testing.T) {
			for says, parts := range map[string][]*model.Part{
				"the document": {layer, text("")},
				"its texts":    {text("nb")},
			} {
				out, err := write(t, parts...)
				require.NoError(t, err)
				assert.Contains(t, out, tc.states, "named by %s", says)
				assert.Contains(t, out, "<source>Hei</source>")
				assert.Contains(t, out, "<target>Bonjour</target>")
			}
			out, err := write(t, text(""))
			require.ErrorContains(t, err, "writer: the file needs its source language, and the content has none")
			assert.Empty(t, out)
		})
	}
}
