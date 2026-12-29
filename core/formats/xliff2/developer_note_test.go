package xliff2_test

import (
	"bytes"
	"testing"

	"github.com/neokapi/neokapi/core/formats/xliff2"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The localization note of a JSX or an XML element is a note of its unit, as the
// comment above an Android string is.
func TestWriter_WritesTheNotesForTheTranslator(t *testing.T) {
	b := model.NewBlock("tu1", "Open")
	b.SourceLocale = model.LocaleEnglish
	b.Properties[model.PropLocNote] = "Verb: opens <the> file"
	b.AddNote(&model.NoteAnnotation{Text: "Menu item", From: model.NoteFromDeveloper})

	var buf bytes.Buffer
	w := xliff2.NewWriter()
	require.NoError(t, w.SetOutputWriter(&buf))
	require.NoError(t, w.Write(t.Context(), testutil.PartsToChannel([]*model.Part{{Type: model.PartBlock, Resource: b}})))
	require.NoError(t, w.Close())
	assert.Contains(t, buf.String(), ">Menu item</note>")
	assert.Contains(t, buf.String(), ">Verb: opens &lt;the")
}
