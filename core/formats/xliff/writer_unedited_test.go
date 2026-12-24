package xliff_test

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A unit nothing edited is written from the bytes the reader read, whatever
// the writer would spell differently when it renders the unit (#3906). Each
// document holds one way an earlier writer changed a document it was given
// unedited; the Okapi Framework's XLIFF test resources hold each in real files.
var uneditedDocuments = map[string]string{
	"candidates in several languages": candidateLanguages,
	"empty targets": `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="a.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>Text to translate</source>
        <target xml:lang="fr"></target>
      </trans-unit>
      <trans-unit id="2">
        <source>More text</source>
        <target state="needs-review-translation" />
      </trans-unit>
      <trans-unit id="3">
        <source>Test sentence.</source>
        <seg-source><mrk mtype="seg" mid="3">Test sentence.</mrk></seg-source>
        <target><mrk mtype="seg" mid="3"/></target>
      </trans-unit>
    </body>
  </file>
</xliff>`,
	"a prefixed target and code": `<?xml version="1.0" encoding="UTF-8"?>
<xlf:xliff version="1.2" xmlns:xlf="urn:oasis:names:tc:xliff:document:1.2">
  <xlf:file original="a.txt" source-language="EN" target-language="DE" datatype="plaintext">
    <xlf:body>
      <xlf:trans-unit id="1">
        <xlf:source xml:lang="EN">A <xlf:g id="1" ctype="bold">bold</xlf:g> word</xlf:source>
        <xlf:target xml:lang="DE">Ein <xlf:g id="1" ctype="bold">fettes</xlf:g> Wort</xlf:target>
      </xlf:trans-unit>
    </xlf:body>
  </xlf:file>
</xlf:xliff>`,
	"CDATA": `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="a.txt" source-language="en" target-language="fr" datatype="html">
    <body>
      <trans-unit id="1">
        <source><![CDATA[<p>a & b</p>]]></source>
        <target><![CDATA[<p>a & c</p>]]></target>
      </trans-unit>
    </body>
  </file>
</xliff>`,
	"a self-closing placeholder with a space before />": `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="a.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>Line<x id="0" /> and <ph id="1" ctype="x-br" /></source>
        <target>Ligne<x id="0" /> et <ph id="1" ctype="x-br" /></target>
      </trans-unit>
    </body>
  </file>
</xliff>`,
	"entities a writer need not use": `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="a.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>a &gt; b &#x41; &apos;c&apos;</source>
        <target>a &gt; b &#65; &quot;c&quot;</target>
      </trans-unit>
    </body>
  </file>
</xliff>`,
	"single-quoted attributes": `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="a.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>One. Two.</source>
        <seg-source><mrk mid='0' mtype='seg'>One.</mrk> <mrk mid='1' mtype='seg'>Two.</mrk></seg-source>
        <target state='translated'><mrk mid='0' mtype='seg'>Un.</mrk> <mrk mid='1' mtype='seg'>Deux.</mrk></target>
      </trans-unit>
    </body>
  </file>
</xliff>`,
}

// TestUneditedUnitIsWrittenAsRead writes each document with no edit, first
// with no writer locale, as a conversion to its own format does, and then
// with the writer locale set to the document's target language and no
// translation given.
func TestUneditedUnitIsWrittenAsRead(t *testing.T) {
	t.Parallel()
	for name, input := range uneditedDocuments {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, input, snippetRoundtripWithSkeleton(t, input), "no writer locale")
			locale := corpusTarget(t, input)
			if locale == "" {
				locale = "fr"
			}
			assert.Equal(t, input, writeEdited(t, input, locale, func(*model.Block) {}), "writer locale %s", locale)
		})
	}
}

// TestEditedUnitIsRendered: an edit renders the edited element from its runs,
// and leaves the elements beside it as they were read.
func TestEditedUnitIsRendered(t *testing.T) {
	t.Parallel()

	t.Run("a translation edited in a CDATA target", func(t *testing.T) {
		t.Parallel()
		input := uneditedDocuments["CDATA"]
		got := writeEdited(t, input, "fr", func(b *model.Block) {
			b.SetTargetRuns("fr", []model.Run{model.TextR("<p>x & y</p>")})
		})
		assert.Contains(t, got, `<source><![CDATA[<p>a & b</p>]]></source>`, "the source is as read")
		assert.Contains(t, got, `<target><![CDATA[<p>x & y</p>]]></target>`, "the edit is written into the section it was made in")
	})

	t.Run("a source edited beside an empty target", func(t *testing.T) {
		t.Parallel()
		input := uneditedDocuments["empty targets"]
		got := writeEdited(t, input, "fr", func(b *model.Block) {
			b.SetSourceRuns([]model.Run{model.TextR("Edited " + model.RunsText(b.SourceRuns()))})
		})
		assert.Contains(t, got, `<source>Edited Text to translate</source>`)
		assert.Contains(t, got, `<target xml:lang="fr"></target>`, "no translation was given, so the target stays empty")
		assert.Contains(t, got, `<target state="needs-review-translation" />`)
	})

	t.Run("a translation given for an empty target", func(t *testing.T) {
		t.Parallel()
		input := uneditedDocuments["empty targets"]
		got := writeEdited(t, input, "fr", func(b *model.Block) {
			if b.ID == "2" {
				b.SetTargetRuns("fr", []model.Run{model.TextR("Plus de texte")})
			}
		})
		assert.Contains(t, got, `<target xml:lang="fr"></target>`, "the unit given nothing is as read")
		assert.Contains(t, got, `<target state="needs-review-translation">Plus de texte</target>`)
	})

	t.Run("a prefixed target edited", func(t *testing.T) {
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
		assert.Contains(t, got, `<xlf:source xml:lang="EN">A <xlf:g id="1" ctype="bold">bold</xlf:g> word</xlf:source>`)
		assert.Contains(t, got, "Wörtchen")
		assert.NotContains(t, got, "fettes</xlf:g> Wort<")
	})
}

// TestIllFormedCharactersAreReplaced documents the one way an unedited
// document is not written as its bytes: a character XML 1.0 forbids (a C0
// control other than tab, line feed and carriage return), literal or as a
// character reference. Such a document is not XML, so the byte-identity
// contract does not cover it. The reader replaces each such character with
// U+FFFD so the rest of the document can be read, and the writer writes what
// was read, which is then a well-formed document.
func TestIllFormedCharactersAreReplaced(t *testing.T) {
	t.Parallel()
	input := `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="a.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>Hello &#x03;</source>
        <target xml:lang="fr">Bonjour ` + "\x03" + `</target>
        <note>&#x1F; in a note</note>
      </trans-unit>
    </body>
  </file>
</xliff>`
	got := snippetRoundtripWithSkeleton(t, input)
	want := strings.NewReplacer("&#x03;", "&#xFFFD;", "\x03", "�", "&#x1F;", "&#xFFFD;").Replace(input)
	assert.Equal(t, want, got)

	dec := xml.NewDecoder(strings.NewReader(got))
	for {
		_, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err, "the written document is well-formed")
	}
}
