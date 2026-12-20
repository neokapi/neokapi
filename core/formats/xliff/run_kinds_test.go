package xliff_test

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const xidFixture = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="page.html" source-language="en" target-language="fr" datatype="html">
    <body>
      <trans-unit id="img-alt">
        <source>A red bicycle</source>
        <target>Un vélo rouge</target>
      </trans-unit>
      <trans-unit id="para">
        <source>See the picture <x id="1" xid="img-alt" equiv-text="image"/> below.</source>
        <target>Voir l'image <x id="1" xid="img-alt" equiv-text="image"/> ci-dessous.</target>
      </trans-unit>
    </body>
  </file>
</xliff>`

// An <x> with an xid references the unit that holds a sub-flow (XLIFF 1.2,
// section 2.4.3): it reads as a sub-block reference, and a document holding
// one is written back as read, and with an edit to the text around it.
func TestXIDReadsAsASubBlockReference(t *testing.T) {
	var para *model.Block
	out := writeEdited(t, xidFixture, "fr", func(b *model.Block) {
		if b.Name != "para" && model.DocumentID(b) != "para" {
			return
		}
		para = b
	})
	require.NotNil(t, para)
	var subs []model.SubRun
	for _, r := range para.SourceRuns() {
		if r.Sub != nil {
			subs = append(subs, *r.Sub)
		}
	}
	assert.Equal(t, []model.SubRun{{ID: "1", Ref: "img-alt", Equiv: "image"}}, subs)
	assert.Equal(t, xidFixture, out, "written as read")

	edited := writeEdited(t, xidFixture, "fr", func(b *model.Block) {
		if model.DocumentID(b) != "para" {
			return
		}
		runs := b.TargetRuns("fr")
		runs[0] = model.TextR("Regardez l'image ")
		b.SetTargetRuns("fr", runs)
	})
	assert.Contains(t, edited, `<target>Regardez l'image <x id="1" xid="img-alt" equiv-text="image"/> ci-dessous.</target>`)
	assert.Equal(t, 1, strings.Count(edited, "Regardez"))
}

// A translation holding a plural is refused, with the reason, rather than
// written as one of its forms: an XLIFF 1.2 unit holds one form of its text.
func TestPluralIsRefusedRatherThanWrittenAsOneForm(t *testing.T) {
	_, err := tryWriteEdited(t, xidFixture, "fr", func(b *model.Block) {
		if model.DocumentID(b) != "img-alt" {
			return
		}
		b.SetTargetRuns("fr", []model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne:   {model.TextR("Un vélo rouge")},
			model.PluralOther: {model.TextR("Des vélos rouges")},
		}}}})
	})
	var refused *format.BlockRefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "img-alt", refused.BlockID)
	assert.Contains(t, err.Error(), "plural or select")
}
