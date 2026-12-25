package connector

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/po"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// bilingual are documents of formats whose files hold translations into one
// language. LANG stands for what names it, and TARGET for the translation of
// their one text.
var bilingual = map[string]struct{ body, named, unnamed, target string }{
	"app.xlf": {
		body:   `<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2"><file original="a" source-language="en" datatype="plaintext"LANG><body><trans-unit id="1"><source>Files</source>TARGET</trans-unit></body></file></xliff>`,
		named:  ` target-language="%"`,
		target: `<target>%</target>`,
	},
	"app2.xlf": {
		body:   `<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" version="2.0" srcLang="en"LANG><file id="f"><unit id="1"><segment><source>Files</source>TARGET</segment></unit></file></xliff>`,
		named:  ` trgLang="%"`,
		target: `<target>%</target>`,
	},
	"app.po": {
		body:    "msgid \"\"\nmsgstr \"\"\nLANG\"Content-Type: text/plain; charset=UTF-8\\n\"\n\nmsgid \"Files\"\nmsgstr \"TARGET\"\n",
		named:   "\"Language: %\\n\"\n",
		unnamed: "\"Language: \\n\"\n",
		target:  "%",
	},
}

func bilingualFile(name, language, translation string) string {
	f := bilingual[name]
	names, target := f.unnamed, ""
	if language != "" {
		names = strings.Replace(f.named, "%", language, 1)
	}
	if translation != "" {
		target = strings.Replace(f.target, "%", translation, 1)
	}
	return strings.NewReplacer("LANG", names, "TARGET", target).Replace(f.body)
}

// A delivery into a file that names its language in another spelling keeps the
// spelling, and one into a file of another language leaves the file as it is.
func TestPublishIntoTheLanguageAFileNames(t *testing.T) {
	for name := range bilingual {
		spelled := "de-DE"
		if name == "app.po" {
			spelled = "de_DE"
		}
		for _, tc := range []struct {
			name, document, there, want string
			left                        platconn.LeftOutReason
			beside                      bool // the file goes beside the document
		}{
			{name: "the document is the translation", document: bilingualFile(name, spelled, "Akten"), want: bilingualFile(name, spelled, "Dateien")},
			{name: "a file in another spelling", document: bilingualFile(name, "", ""), there: bilingualFile(name, spelled, "Akten"), want: "the spelling"},
			{name: "a template that names its own language", document: bilingualFile(name, "en", "Files"), want: bilingualFile(name, "de", "Dateien"), beside: true},
			{name: "a document that names its source language", document: bilingualFile(name, "en", "Akten"), want: bilingualFile(name, "de", "Dateien")},
			{name: "a document of another language", document: bilingualFile(name, "fr", "Fichiers"), left: platconn.LeftOutOtherLanguage},
			{name: "a file of another language", document: bilingualFile(name, "", ""), there: bilingualFile(name, "fr", "Fichiers"), left: platconn.LeftOutOtherLanguage},
		} {
			t.Run(name+" "+tc.name, func(t *testing.T) {
				base := t.TempDir()
				c := setupFileConnector(t, base)
				path := name
				writeFile(t, base, name, tc.document)
				if tc.there != "" || tc.beside {
					path = "de/" + name
				}
				if tc.there != "" {
					writeFile(t, base, path, tc.there)
				}
				german := translated(t, c, name, path, map[string]string{"Files": "Dateien"})
				german.Locale = "de"
				report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{german}, platconn.PublishOptions{})
				require.NoError(t, err)
				got := readFile(t, base, path)
				switch {
				case tc.left != "":
					require.Len(t, report.LeftOut, 1)
					assert.Equal(t, tc.left, report.LeftOut[0].Reason)
					want := tc.there
					if want == "" {
						want = tc.document
					}
					assert.Equal(t, want, got, "the file stays")
				case tc.there != "":
					assert.Contains(t, got, "Dateien")
					assert.Contains(t, got, spelled)
				default:
					assert.Equal(t, tc.want, got)
				}
			})
		}
	}
}

// unreadPO reads PO files whose language it can't read, as one over the limit
// of a read.
type unreadPO struct{ *po.Reader }

func (unreadPO) TranslationLanguages(io.Reader) ([]model.LocaleID, error) {
	return nil, safeio.ErrByteBudget
}

// A delivery into a document that names its source language, or none, keeps the
// translation of a text it has no words for.
func TestPublishKeepsATranslationItHasNoWordsFor(t *testing.T) {
	second := map[string][2]string{
		"app.xlf":  {`</body>`, `<trans-unit id="2"><source>Folders</source><target>Ordner</target></trans-unit></body>`},
		"app2.xlf": {`</file>`, `<unit id="2"><segment><source>Folders</source><target>Ordner</target></segment></unit></file>`},
		"app.po":   {"msgid \"Files\"", "msgid \"Folders\"\nmsgstr \"Ordner\"\n\nmsgid \"Files\""},
	}
	for name, add := range second {
		for _, language := range []string{"", "en"} {
			t.Run(name+" "+language, func(t *testing.T) {
				base := t.TempDir()
				c := setupFileConnector(t, base)
				writeFile(t, base, name, strings.Replace(bilingualFile(name, language, "Akten"), add[0], add[1], 1))
				german := translated(t, c, name, name, map[string]string{"Files": "Dateien"})
				german.Locale = "de"
				require.Len(t, german.Texts, 2)
				report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{german}, platconn.PublishOptions{})
				require.NoError(t, err)
				require.Empty(t, report.LeftOut)
				got := readFile(t, base, name)
				assert.Contains(t, got, "Dateien")
				assert.NotContains(t, got, "Akten")
				assert.Contains(t, got, "Ordner")
			})
		}
	}
}

// A file whose language can't be read can hold any. A delivery leaves it as it
// is and says so, and writes the other ones.
func TestPublishLeavesAFileWhoseLanguageCantBeRead(t *testing.T) {
	base := t.TempDir()
	c := setupFileConnector(t, base)
	french := bilingualFile("app.po", "fr", "Fichiers")
	writeFile(t, base, "app.po", bilingualFile("app.po", "", ""))
	writeFile(t, base, "de/app.po", french)
	writeFile(t, base, "app.xlf", bilingualFile("app.xlf", "", ""))
	catalog := translated(t, c, "app.po", "de/app.po", map[string]string{"Files": "Dateien"})
	other := translated(t, c, "app.xlf", "de/app.xlf", map[string]string{"Files": "Dateien"})
	catalog.Locale, other.Locale = "de", "de"
	c.formatRegistry.RegisterReader("po", func() format.DataFormatReader { return unreadPO{po.NewReader()} }, po.NewReader().Signature(), "PO")

	report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{catalog, other}, platconn.PublishOptions{})
	require.NoError(t, err)
	require.Len(t, report.LeftOut, 1)
	assert.Equal(t, "de/app.po", report.LeftOut[0].Path)
	assert.Equal(t, platconn.LeftOutUnreadable, report.LeftOut[0].Reason)
	assert.Equal(t, french, readFile(t, base, "de/app.po"))
	assert.Contains(t, readFile(t, base, "de/app.xlf"), "Dateien")
}
