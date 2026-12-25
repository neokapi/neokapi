package connector

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/model"
)

// catalog is an Xcode string catalog of one string with one form of it for
// each count, each in the languages of entries.
func catalog(entries ...string) string {
	return `{
  "sourceLanguage" : "en",
  "strings" : {
    "Files" : {
      "comment" : "The title of the list",
      "localizations" : {
` + strings.Join(entries, ",\n") + `
      }
    },
    "Kapi" : {
      "shouldTranslate" : false
    }
  },
  "version" : "1.0"
}
`
}

func localized(language, state, words string) string {
	return fmt.Sprintf(`        "%s" : {
          "stringUnit" : {
            "state" : "%s",
            "value" : "%s"
          }
        }`, language, state, words)
}

// memory is a TMX file of one text in some languages.
func memory(tuvs ...string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4">
  <header creationtool="x" creationtoolversion="1" segtype="sentence" o-tmf="x" adminlang="en" srclang="en" datatype="plaintext"/>
  <body>
    <!-- the list -->
    <tu tuid="files">
      ` + strings.Join(tuvs, "") + `</tu>
  </body>
</tmx>
`
}

func tuv(language, words string) string {
	return fmt.Sprintf(`<tuv xml:lang="%s"><seg>%s</seg></tuv>`, language, words)
}

// A file of a multilingual format takes every language of a delivery, whatever
// file they go to, and keeps the ones it has. Two languages delivered at once
// make the same file as one after the other, and delivering them again changes
// nothing.
func TestPublishWritesEveryLanguageIntoOneFile(t *testing.T) {
	en, fr := localized("en", "translated", "Files"), localized("fr", "needs_review", "Fichiers")
	de, es := localized("de", "translated", "Dateien"), localized("es", "translated", "Archivos")
	it := localized("it", "needs_review", "File")
	for _, tc := range []struct {
		name, source, path string
		document, there    string
		want               string
		byTurns            string // where the order of the deliveries shows
	}{
		{name: "a catalog, into itself", source: "App.xcstrings", path: "App.xcstrings",
			document: catalog(en, fr), want: catalog(de, en, es, fr)},
		{name: "a catalog, into a new file", source: "App.xcstrings", path: "out/App.xcstrings",
			document: catalog(en, fr), want: catalog(de, en, es, fr)},
		{name: "a catalog, into a file with a language of its own", source: "App.xcstrings", path: "out/App.xcstrings",
			document: catalog(en), there: catalog(en, it), want: catalog(de, en, es, it)},
		{name: "a catalog, into a file with other wording", source: "App.xcstrings", path: "out/App.xcstrings",
			document: catalog(en, fr), there: catalog(localized("de", "needs_review", "Akten"), en, localized("fr", "translated", "Mes fichiers")),
			want: catalog(localized("de", "needs_review", "Dateien"), en, es, localized("fr", "translated", "Mes fichiers"))},
		{name: "a memory, into itself", source: "app.tmx", path: "app.tmx",
			document: memory(tuv("en", "Files"), tuv("fr", "Fichiers"), "\n    "),
			want:     memory(tuv("en", "Files"), tuv("fr", "Fichiers"), "\n    "+tuv("de", "Dateien"), tuv("es", "Archivos")),
			byTurns:  memory(tuv("en", "Files"), tuv("fr", "Fichiers"), "\n    "+tuv("es", "Archivos"), tuv("de", "Dateien"))},
		{name: "a memory, into a file with a language of its own", source: "app.tmx", path: "out/app.tmx",
			document: memory(tuv("en", "Files"), "\n    "), there: memory(tuv("en", "Files"), tuv("it", "File")),
			want: memory(tuv("en", "Files"), "\n    "+tuv("de", "Dateien"), tuv("es", "Archivos"), tuv("it", "File"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			delivered := func(t *testing.T, together bool) string {
				base := t.TempDir()
				c := setupFileConnector(t, base)
				writeFile(t, base, tc.source, tc.document)
				if tc.there != "" {
					writeFile(t, base, tc.path, tc.there)
				}
				german := translated(t, c, tc.source, tc.path, map[string]string{"Files": "Dateien"})
				german.Locale = "de"
				spanish := translated(t, c, tc.source, tc.path, map[string]string{"Files": "Archivos"})
				spanish.Locale = "es"
				both := []platconn.DocumentTranslation{german, spanish}
				deliveries := [][]platconn.DocumentTranslation{both}
				if !together {
					deliveries = [][]platconn.DocumentTranslation{both[1:], both[:1]}
				}
				for _, docs := range deliveries {
					report, err := c.Publish(t.Context(), docs, platconn.PublishOptions{})
					require.NoError(t, err)
					assert.Equal(t, platconn.PublishReport{Outcome: platconn.PublishUpdated, Files: 1}, report)
				}
				got := readFile(t, base, tc.path)
				for _, docs := range [][]platconn.DocumentTranslation{both, both[:1], both[1:]} {
					report, err := c.Publish(t.Context(), docs, platconn.PublishOptions{})
					require.NoError(t, err)
					assert.Equal(t, platconn.PublishReport{Outcome: platconn.PublishUnchanged}, report, "the languages are there")
				}
				assert.Equal(t, got, readFile(t, base, tc.path))
				if tc.source != tc.path {
					assert.Equal(t, tc.document, readFile(t, base, tc.source), "the document stays")
				}
				return got
			}
			assert.Equal(t, tc.want, delivered(t, true))
			assert.Equal(t, cmp.Or(tc.byTurns, tc.want), delivered(t, false), "one after the other")
		})
	}
}

// A string keeps its other languages when the document has changed its words,
// and a file nobody can read is left alone.
func TestPublishKeepsTheLanguagesOfAChangedString(t *testing.T) {
	base := t.TempDir()
	c := setupFileConnector(t, base)
	writeFile(t, base, "App.xcstrings", catalog(localized("en", "translated", "Files")))
	there := catalog(localized("en", "translated", "Documents"), localized("it", "translated", "Documenti"))
	writeFile(t, base, "out/App.xcstrings", there)
	german := translated(t, c, "App.xcstrings", "out/App.xcstrings", map[string]string{"Files": "Dateien"})
	german.Locale = "de"

	_, err := c.Publish(t.Context(), []platconn.DocumentTranslation{german}, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, catalog(localized("de", "translated", "Dateien"), localized("en", "translated", "Files"), localized("it", "translated", "Documenti")),
		readFile(t, base, "out/App.xcstrings"))

	writeFile(t, base, "out/App.xcstrings", there[:len(there)/2])
	report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{german}, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, []platconn.LeftOut{{Path: "out/App.xcstrings", Reason: platconn.LeftOutUnreadable}}, report.LeftOut)
	assert.Equal(t, there[:len(there)/2], readFile(t, base, "out/App.xcstrings"))
}

// A catalog whose document is not in the repository takes the languages by key,
// where its text is the one that was translated.
func TestPublishUpdatesACatalogWithoutItsDocument(t *testing.T) {
	base := t.TempDir()
	c := setupFileConnector(t, base)
	en, fr := localized("en", "translated", "Files"), localized("fr", "translated", "Fichiers")
	writeFile(t, base, "App.xcstrings", catalog(en))
	var docs []platconn.DocumentTranslation
	for language, words := range map[model.LocaleID]string{"de": "Dateien", "es": "Archivos"} {
		doc := translated(t, c, "App.xcstrings", "out/App.xcstrings", map[string]string{"Files": words})
		doc.Source, doc.Locale = "elsewhere/App.xcstrings", language
		docs = append(docs, doc)
	}
	writeFile(t, base, "out/App.xcstrings", catalog(en, fr))

	report, err := c.Publish(t.Context(), docs, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, platconn.PublishReport{Outcome: platconn.PublishUpdated, Files: 1}, report)
	assert.Equal(t, catalog(localized("de", "translated", "Dateien"), en, localized("es", "translated", "Archivos"), fr), readFile(t, base, "out/App.xcstrings"))

	changed := catalog(localized("en", "translated", "Documents"), fr)
	writeFile(t, base, "out/App.xcstrings", changed)
	report, err = c.Publish(t.Context(), docs, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, platconn.PublishReport{Outcome: platconn.PublishUnchanged, LeftOut: []platconn.LeftOut{
		{Path: filepath.ToSlash("out/App.xcstrings"), Reason: platconn.LeftOutPartly, Texts: 2},
	}}, report)
	assert.Equal(t, changed, readFile(t, base, "out/App.xcstrings"))
}
