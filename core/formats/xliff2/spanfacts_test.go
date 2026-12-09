package xliff2_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats/xliff2"
	"github.com/neokapi/neokapi/core/model"
)

// A marker that declares the language of its content (ITS Language
// Information, as xml:lang or its:lang) becomes a span fact, and an edit that
// rebuilds the segment writes the language back with the attribute it was read
// from.
const languageDoc = `<?xml version="1.0"?>
<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" xmlns:its="http://www.w3.org/2005/11/its" version="2.0" srcLang="en">
  <file id="f1"><unit id="u1"><segment>
    <source>Grind with <mrk id="m1" type="generic" xml:lang="it">sprezzatura</mrk>, <mrk id="m2" type="generic" its:lang="la">festina lente</mrk> and <mrk id="m3" type="generic">care</mrk></source>
  </segment></unit></file>
</xliff>`

func languages(b *model.Block) map[string]string {
	out := map[string]string{}
	for _, f := range b.SpanFacts() {
		out[f.Text(b.SourceRuns())] = f.Language
	}
	return out
}

func TestReadRecordsMarkerLanguageAsSpanFact(t *testing.T) {
	t.Parallel()
	b := readOneBlock(t, languageDoc)
	assert.Equal(t, map[string]string{"sprezzatura": "it", "festina lente": "la"}, languages(b))
}

func TestMarkerLanguageSurvivesAnEdit(t *testing.T) {
	t.Parallel()
	paths := map[string]func(t *testing.T) string{
		"without a skeleton": func(t *testing.T) string {
			b := readOneBlock(t, languageDoc)
			brew(t, b)
			return writeBlocks(t, b)
		},
		"through the skeleton": func(t *testing.T) string {
			return skeletonEdit(t, languageDoc, func(b *model.Block) { brew(t, b) })
		},
		"patching the parsed document": func(t *testing.T) string {
			return domWrite(t, languageDoc, func(b *model.Block) { brew(t, b) })
		},
	}
	for name, write := range paths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := write(t)
			assert.Contains(t, out, `xml:lang="it"`, out)
			assert.Contains(t, out, `its:lang="la"`, out)
			assert.Contains(t, out, `xmlns:its="http://www.w3.org/2005/11/its"`, "the prefix is declared: %s", out)
			back := readOneBlock(t, out)
			require.Equal(t, "Brew with sprezzatura, festina lente and care", back.SourceText())
			assert.Equal(t, map[string]string{"sprezzatura": "it", "festina lente": "la"}, languages(back))
		})
	}
}

// A lang attribute counts only in the XML namespace or the ITS namespace, under
// whatever prefix the document binds to ITS: foo:lang is someone else's
// attribute, and its name never reaches the writer.
const prefixedLangDoc = `<?xml version="1.0"?>
<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" xmlns:i="http://www.w3.org/2005/11/its" xmlns:foo="urn:example:foo" version="2.0" srcLang="en">
  <file id="f1"><unit id="u1"><segment>
    <source>Grind with <mrk id="m1" type="generic" i:lang="la">festina lente</mrk> and <mrk id="m2" type="generic" foo:lang="it">sprezzatura</mrk></source>
  </segment></unit></file>
</xliff>`

func TestMarkerLanguageReadsOnlyTheXMLAndITSNamespaces(t *testing.T) {
	t.Parallel()
	b := readOneBlock(t, prefixedLangDoc)
	assert.Equal(t, map[string]string{"festina lente": "la"}, languages(b))

	// Read through the skeleton too, where the segment markup is parsed on its
	// own and the prefix binding comes from the enclosing elements.
	skel := skeletonEdit(t, prefixedLangDoc, func(b *model.Block) {
		assert.Equal(t, map[string]string{"festina lente": "la"}, languages(b))
	})
	assert.Contains(t, skel, `i:lang="la"`, "an unedited segment keeps its markup: %s", skel)

	brew(t, b)
	out := writeBlocks(t, b)
	assert.Contains(t, out, `its:lang="la"`, "written under the canonical prefix: %s", out)
	assert.Contains(t, out, `xmlns:its="http://www.w3.org/2005/11/its"`, out)
	assert.NotContains(t, out, `i:lang`, out)
	assert.Equal(t, map[string]string{"festina lente": "la"}, languages(readOneBlock(t, out)))
}

// The attribute name the writer uses comes from a fixed set, whatever a span
// property asks for: lang_attr can be set by any reader or tool.
func TestMarkerLanguageAttributeNameIsNeverTakenFromInput(t *testing.T) {
	t.Parallel()
	for _, hostile := range []string{`onclick`, `foo:lang`, `xmlns:its`, `x="1" onload`} {
		t.Run(hostile, func(t *testing.T) {
			t.Parallel()
			b := readOneBlock(t, languageDoc)
			for i := range b.Overlays {
				if b.Overlays[i].Type != xliff2.OverlayMrk {
					continue
				}
				for j := range b.Overlays[i].Spans {
					b.Overlays[i].Spans[j].Props["lang_attr"] = hostile
				}
			}
			brew(t, b)
			out := writeBlocks(t, b)
			assert.NotContains(t, out, hostile+`="`, out)
			assert.NotContains(t, out, `its:lang`, out)
			assert.Contains(t, out, `xml:lang="la"`, "falls back to xml:lang: %s", out)
			assert.Equal(t, map[string]string{"sprezzatura": "it", "festina lente": "la"}, languages(readOneBlock(t, out)))
		})
	}
}
