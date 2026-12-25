package connector

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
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
		}{
			{name: "the document is the translation", document: bilingualFile(name, spelled, "Akten"), want: bilingualFile(name, spelled, "Dateien")},
			{name: "a file in another spelling", document: bilingualFile(name, "", ""), there: bilingualFile(name, spelled, "Akten"), want: "the spelling"},
			{name: "a document of another language", document: bilingualFile(name, "fr", "Fichiers"), left: platconn.LeftOutOtherLanguage},
			{name: "a file of another language", document: bilingualFile(name, "", ""), there: bilingualFile(name, "fr", "Fichiers"), left: platconn.LeftOutOtherLanguage},
		} {
			t.Run(name+" "+tc.name, func(t *testing.T) {
				base := t.TempDir()
				c := setupFileConnector(t, base)
				path := name
				writeFile(t, base, name, tc.document)
				if tc.there != "" {
					path = "de/" + name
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
