package xliff_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/xliff"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A document is written in the encoding its XML declaration names, and an
// edited element keeps the spelling the reader read wherever the edit left
// it alone: its element names with their prefixes, its tags, and the
// entity and character references of the text the edit did not change
// (#3906).

// windows1252Document declares windows-1252 and holds bytes only that
// encoding gives these characters: 0xE9 is é and 0x80 is the euro sign.
const windows1252Document = "<?xml version=\"1.0\" encoding=\"windows-1252\"?>\n" +
	"<xliff version=\"1.2\" xmlns=\"urn:oasis:names:tc:xliff:document:1.2\">\n" +
	"  <file original=\"a.txt\" source-language=\"en\" target-language=\"fr\" datatype=\"plaintext\">\n" +
	"    <body>\n" +
	"      <trans-unit id=\"1\">\n" +
	"        <source>Price: 5 \x80</source>\n" +
	"        <target>Prix\xa0: 5 \x80</target>\n" +
	"      </trans-unit>\n" +
	"      <trans-unit id=\"2\">\n" +
	"        <source>Coffee</source>\n" +
	"        <target>Caf\xe9</target>\n" +
	"      </trans-unit>\n" +
	"    </body>\n" +
	"  </file>\n" +
	"</xliff>\n"

func TestDeclaredEncodingIsWrittenBack(t *testing.T) {
	t.Parallel()

	t.Run("unedited", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, windows1252Document, snippetRoundtripWithSkeleton(t, windows1252Document), "no writer locale")
		assert.Equal(t, windows1252Document, writeEdited(t, windows1252Document, "fr", func(*model.Block) {}), "writer locale fr")
	})

	t.Run("an edit the encoding can hold", func(t *testing.T) {
		t.Parallel()
		got := writeEdited(t, windows1252Document, "fr", func(b *model.Block) {
			if b.ID == "2" {
				b.SetTargetRuns("fr", []model.Run{model.TextR("Café crème")})
			}
		})
		want := strings.Replace(windows1252Document, "Caf\xe9</target>", "Caf\xe9 cr\xe8me</target>", 1)
		assert.Equal(t, want, got)
	})

	t.Run("an edit with a character the encoding cannot hold", func(t *testing.T) {
		t.Parallel()
		// U+0162 has no byte in windows-1252. XML 1.0 lets a character
		// reference stand for any character in content, so the writer writes
		// one there and the document keeps its declaration.
		got := writeEdited(t, windows1252Document, "fr", func(b *model.Block) {
			if b.ID == "2" {
				b.SetTargetRuns("fr", []model.Run{model.TextR("Ţap €")})
			}
		})
		want := strings.Replace(windows1252Document, "Caf\xe9</target>", "&#x0162;ap \x80</target>", 1)
		assert.Equal(t, want, got)
	})
}

// TestOutputEncodingOverridesTheDeclaration: output.encoding names the
// charset the document is written in, and the declaration says so.
func TestOutputEncodingOverridesTheDeclaration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	reader := xliff.NewReader()
	writer := xliff.NewWriter()
	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	reader.SetSkeletonStore(store)
	writer.SetSkeletonStore(store)
	require.NoError(t, reader.Open(ctx, testutil.RawDocFromString(windows1252Document, model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(ctx))
	require.NoError(t, reader.Close())

	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.SetOutputOptions(format.OutputOptions{Encoding: "UTF-8"}))
	require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())

	want := strings.NewReplacer(`encoding="windows-1252"`, `encoding="UTF-8"`,
		"\x80", "\u20ac", "\xa0", "\u00a0", "\xe9", "\u00e9").Replace(windows1252Document)
	assert.Equal(t, want, buf.String())
}

func TestEditedElementKeepsItsSpelling(t *testing.T) {
	t.Parallel()

	t.Run("a prefixed target and its codes", func(t *testing.T) {
		t.Parallel()
		input := uneditedDocuments["a prefixed target and code"]
		got := writeEdited(t, input, "DE", func(b *model.Block) {
			runs := b.TargetRuns("DE")
			for i, r := range runs {
				if r.Text != nil && r.Text.Text == " Wort" {
					runs[i] = model.TextR(" Wörtchen")
				}
			}
			b.SetTargetRuns("DE", runs)
		})
		want := strings.Replace(input, "fettes</xlf:g> Wort</xlf:target>", "fettes</xlf:g> Wörtchen</xlf:target>", 1)
		assert.Equal(t, want, got)
	})

	t.Run("references in text the edit did not change", func(t *testing.T) {
		t.Parallel()
		input := uneditedDocuments["entities a writer need not use"]
		got := writeEdited(t, input, "fr", func(b *model.Block) {
			b.SetTargetRuns("fr", []model.Run{model.TextR(model.RunsText(b.TargetRuns("fr")) + " d")})
		})
		want := strings.Replace(input, "&quot;c&quot;</target>", "&quot;c&quot; d</target>", 1)
		assert.Equal(t, want, got)
	})

	t.Run("references on both sides of a change", func(t *testing.T) {
		t.Parallel()
		input := uneditedDocuments["entities a writer need not use"]
		got := writeEdited(t, input, "fr", func(b *model.Block) {
			b.SetTargetRuns("fr", []model.Run{model.TextR(strings.Replace(model.RunsText(b.TargetRuns("fr")), " b ", " <b> ", 1))})
		})
		want := strings.Replace(input, "<target>a &gt; b &#65;", "<target>a &gt; &lt;b> &#65;", 1)
		assert.Equal(t, want, got)
	})

	t.Run("a change inside a CDATA section", func(t *testing.T) {
		t.Parallel()
		input := uneditedDocuments["CDATA"]
		got := writeEdited(t, input, "fr", func(b *model.Block) {
			b.SetTargetRuns("fr", []model.Run{model.TextR("<p>a & d</p>")})
		})
		want := strings.Replace(input, "<target><![CDATA[<p>a & c</p>]]>", "<target><![CDATA[<p>a & d</p>]]>", 1)
		assert.Equal(t, want, got)
	})

	t.Run("tags, quotes and CDATA beside the change", func(t *testing.T) {
		t.Parallel()
		input := `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="a.txt" source-language="en" target-language="fr" datatype="html">
    <body>
      <trans-unit id="1">
        <source>Line<x id="0" /> and <g id='1'>bold</g> <![CDATA[<b>]]></source>
        <target state='translated'>Ligne<x id="0" /> et <g id='1'>gras</g> <![CDATA[<b>]]></target>
      </trans-unit>
    </body>
  </file>
</xliff>`
		got := writeEdited(t, input, "fr", func(b *model.Block) {
			runs := b.TargetRuns("fr")
			for i, r := range runs {
				if r.Text != nil && r.Text.Text == "gras" {
					runs[i] = model.TextR("en gras")
				}
			}
			b.SetTargetRuns("fr", runs)
		})
		want := strings.Replace(input, "<g id='1'>gras</g>", "<g id='1'>en gras</g>", 1)
		assert.Equal(t, want, got)
	})
}
