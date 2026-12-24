package html_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format/spec"
	htmlfmt "github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/model"
)

// The reader puts a reference to a block in place of a translatable attribute
// value. The characters such a reference starts with are plain content when
// the document holds them: they are written back where they stood, and no text
// of another block takes their place.
func TestReferenceCharactersOfTheDocument(t *testing.T) {
	const ref = "\x00BLOCK:tu2\x00"
	for name, doc := range map[string]string{
		"comment":        "<p>one <!-- " + ref + " --> two <img alt=\"three\"></p><p>four</p>",
		"nested comment": "<p>one <b>two <!-- " + ref + ref + " --></b> <img alt=\"three\"></p><p>four</p>",
		"attribute":      "<p>one <img alt=\"three\" data-x=\"" + ref + "\"> <b data-x='" + ref + "'>two</b></p><p>four</p>",
		"text":           "<p>one " + ref + " two <img alt=\"three\"></p><p>four</p>",
		"loose text":     "<div>\n  one " + ref + " two <p>four <img alt=\"three\"></p></div>",
		"script":         "<p>one <script>x(\"" + ref + "\")</script> two <img alt=\"three\"></p><p>four</p>",
		"end tag":        "<p>one </br " + ref + "> <b>two</b " + ref + "> <img alt=\"three\"></p><p>four</p>",
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, doc, roundtripWithSkeleton(t, doc), "written unchanged")

			parts, store := lossRead(t, doc, true)
			defer store.Close()
			out := lossWrite(t, doc, parts, store, true)
			assert.Equal(t, upperNoSpace(doc), upperNoSpace(out), "translated")
			for _, word := range []string{"ONE", "TWO", "THREE", "FOUR"} {
				assert.Equal(t, 1, strings.Count(out, word), word)
			}
		})
	}
}

func upperNoSpace(s string) string { return strings.ToUpper(strings.Join(strings.Fields(s), "")) }

// HTML text cannot hold a NUL. The words of a translation that has one are
// written without a reference in them.
func TestReferenceCharactersInATranslation(t *testing.T) {
	doc := `<p>one <img alt="three"></p>`
	parts, store := lossRead(t, doc, true)
	defer store.Close()
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && !b.IsReferent {
			b.SetTargetText(model.LocaleFrench, "un \x00BLOCK:tu2\x00")
		}
	}
	writer := htmlfmt.NewWriter()
	writer.SetSkeletonStore(store)
	writer.SetLocale(model.LocaleFrench)
	out, err := spec.WriteParts(writer, parts, []byte(doc))
	require.NoError(t, err)
	assert.Equal(t, "<p>un BLOCK:tu2\x00</p>", string(out))
}
