package xcstrings_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/xcstrings"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// catalog is a document around the entries of its strings object.
func catalog(entries string) string {
	return "{\n  \"sourceLanguage\" : \"en\",\n  \"strings\" : {\n" + entries + "  },\n  \"version\" : \"1.0\"\n}\n"
}

// leaf is one plain localization, laid out as Xcode writes it.
func leaf(lang, state, value string) string {
	return "        \"" + lang + "\" : {\n          \"stringUnit\" : {\n            \"state\" : \"" + state +
		"\",\n            \"value\" : \"" + value + "\"\n          }\n        }"
}

func entry(key, localizations string) string {
	return "    \"" + key + "\" : {\n      \"localizations\" : {\n" + localizations + "\n      }\n    }"
}

// translated writes in once in every way the writer has: from the original's
// bytes, from a stored skeleton, and from one read while it is written. words
// are the translations into lang, by the name of the block or its source text.
func translated(t *testing.T, in string, lang model.LocaleID, words map[string]string) map[string]string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "Localizable.xcstrings")
	require.NoError(t, os.WriteFile(path, []byte(in), 0o644))
	out := map[string]string{}
	for _, way := range []string{"original", "skeleton", "streaming"} {
		f, err := os.Open(path)
		require.NoError(t, err)
		reader, writer := xcstrings.NewReader(), xcstrings.NewWriter()
		doc := &model.RawDocument{URI: path, SourceLocale: model.LocaleEnglish, Encoding: "UTF-8", Reader: f, ReaderAt: f}
		var store *format.SkeletonStore
		switch way {
		case "skeleton":
			store, err = format.NewSkeletonStore()
			require.NoError(t, err)
			defer store.Close()
		case "streaming":
			store = format.NewStreamingSkeletonStore()
		}
		if store != nil {
			reader.SetSkeletonStore(store)
			writer.SetSkeletonStore(store)
		}
		require.NoError(t, reader.Open(t.Context(), doc))
		parts := make(chan *model.Part, 256)
		var readErr error
		read := func() {
			defer close(parts)
			defer reader.Close()
			for res := range reader.Read(t.Context()) {
				if res.Part == nil {
					readErr = errors.Join(readErr, res.Error)
					continue
				}
				if b, ok := res.Part.Resource.(*model.Block); ok && !b.HasTarget(lang) {
					w, ok := words[b.Name]
					if !ok {
						w, ok = words[model.RenderRunsWithData(b.SourceRuns())]
					}
					if ok {
						b.SetTargetText(lang, w)
					}
				}
				parts <- res.Part
			}
			if way == "streaming" {
				store.CloseWrite()
			}
		}
		if way == "streaming" {
			go read()
		} else {
			read()
		}
		var buf bytes.Buffer
		require.NoError(t, writer.SetOutputWriter(&buf))
		writer.SetLocale(lang)
		require.NoError(t, writer.Write(t.Context(), parts))
		require.NoError(t, writer.Close())
		require.NoError(t, readErr)
		out[way] = buf.String()
	}
	return out
}

// A catalog holds every language in one file, so writing one of them leaves the
// source and each other language as they were.
func TestWriter_AddsALanguageAndKeepsTheOthers(t *testing.T) {
	en, fr := leaf("en", "translated", "Save"), leaf("fr", "needs_review", "Enregistrer")
	words := map[string]string{
		"Save": "Sichern", "Close": "Schließen", "%d item": "%d Objekt", "%d items": "%d Objekte",
		"%arg photo": "%arg Foto", "%arg photos": "%arg Fotos", "n/cs/one": "of the Czech leaf",
	}
	czech := `"cs" : { "variations" : { "plural" : { "few" : { "stringUnit" : { "state" : "translated", "value" : "%d položky" } }, ` +
		`"one" : { "stringUnit" : { "state" : "translated", "value" : "%d položka" } } } } }`
	plural := func(lang, one, state, other string) string {
		unit := func(state, value string) string {
			return `{ "stringUnit" : { "state" : "` + state + `", "value" : "` + value + `" } }`
		}
		return `"` + lang + `" : { "variations" : { "plural" : { "one" : ` + unit("translated", one) + `, "other" : ` + unit(state, other) + ` } } }`
	}
	photos := func(lang, one, other string) string {
		return `"` + lang + `" : { "variations" : { "substitutions" : { "n" : { "argNum" : 2, "formatSpecifier" : "lld", ` +
			`"variations" : { "plural" : { "one" : { "stringUnit" : { "state" : "translated", "value" : "` + one +
			`" } }, "other" : { "stringUnit" : { "state" : "translated", "value" : "` + other + `" } } } } } } } }`
	}
	oneLine := func(key, localizations string) string {
		return `    "` + key + `" : { "comment" : "a \"}\" in a comment", "localizations" : { ` + localizations + " } }\n"
	}
	for name, tc := range map[string]struct {
		lang     model.LocaleID
		in, want string
	}{
		"before the others": {
			lang: "de",
			in:   entry("save", en+",\n"+fr) + "\n",
			want: entry("save", leaf("de", "translated", "Sichern")+",\n"+en+",\n"+fr) + "\n",
		},
		"after the others": {
			lang: "nb",
			in:   entry("save", en+",\n"+fr) + "\n",
			want: entry("save", en+",\n"+fr+",\n"+leaf("nb", "translated", "Sichern")) + "\n",
		},
		"a language the entry has": {
			lang: "fr",
			in:   entry("save", en+",\n"+fr) + "\n",
			want: entry("save", en+",\n"+fr) + "\n",
		},
		"a language the entry has in another spelling": {
			lang: "pt-br",
			in:   entry("save", en+",\n"+leaf("pt-BR", "translated", "Salvar")) + "\n",
			want: entry("save", en+",\n"+leaf("pt-BR", "translated", "Salvar")) + "\n",
		},
		"the source language": {
			lang: "en",
			in:   entry("save", en+",\n"+fr) + "\n",
			want: entry("save", en+",\n"+fr) + "\n",
		},
		"where the key is the source": {
			lang: "de",
			in:   entry("Close", leaf("fr", "translated", "Fermer")) + "\n",
			want: entry("Close", leaf("de", "translated", "Schließen")+",\n"+leaf("fr", "translated", "Fermer")) + "\n",
		},
		"only to the entries that got a translation": {
			lang: "de",
			in:   entry("strings", leaf("en", "translated", "Undo")) + ",\n" + entry("save", en) + "\n",
			want: entry("strings", leaf("en", "translated", "Undo")) + ",\n" +
				entry("save", leaf("de", "translated", "Sichern")+",\n"+en) + "\n",
		},
		"with its plural forms": {
			lang: "de",
			in:   oneLine("n", plural("en", "%d item", "translated", "%d items")+", "+plural("fr", "%d objet", "translated", "%d objets")),
			want: oneLine("n", plural("de", "%d Objekt", "translated", "%d Objekte")+", "+
				plural("en", "%d item", "translated", "%d items")+", "+plural("fr", "%d objet", "translated", "%d objets")),
		},
		"with the plural forms of the source": {
			lang: "de",
			in:   oneLine("n", czech+", "+plural("en", "%d item", "translated", "%d items")),
			want: oneLine("n", czech+", "+plural("de", "%d Objekt", "translated", "%d Objekte")+", "+plural("en", "%d item", "translated", "%d items")),
		},
		"with a form nobody translated left empty": {
			lang: "de",
			in:   oneLine("n", plural("en", "%d item", "translated", "All of them")),
			want: oneLine("n", plural("de", "%d Objekt", "new", "")+", "+plural("en", "%d item", "translated", "All of them")),
		},
		"with the arguments of a substitution": {
			lang: "de",
			in:   oneLine("p", photos("en", "%arg photo", "%arg photos")),
			want: oneLine("p", photos("de", "%arg Foto", "%arg Fotos")+", "+photos("en", "%arg photo", "%arg photos")),
		},
	} {
		t.Run(name, func(t *testing.T) {
			for way, got := range translated(t, catalog(tc.in), tc.lang, words) {
				assert.Equal(t, catalog(tc.want), got, "written from the %s", way)
			}
		})
	}
}

// Translating a catalog into two languages, one after the other, ends with both
// and with the source text.
func TestWriter_TwoLanguagesOneAfterTheOther(t *testing.T) {
	en := leaf("en", "translated", "Save")
	german := translated(t, catalog(entry("save", en)+"\n"), "de", map[string]string{"Save": "Sichern"})["original"]
	both := translated(t, german, "fr", map[string]string{"Save": "Enregistrer"})
	want := catalog(entry("save", leaf("de", "translated", "Sichern")+",\n"+en+",\n"+leaf("fr", "translated", "Enregistrer")) + "\n")
	for way, got := range both {
		assert.Equal(t, want, got, "written from the %s", way)
	}
}

// A project can have each added translation marked for review.
func TestWriter_AddsALanguageInTheConfiguredState(t *testing.T) {
	parts, _ := readParts(t, filepath.Join("testdata", "plural.xcstrings"))
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok {
			b.SetTargetText("de", "Objekte")
		}
	}
	w := xcstrings.NewWriter()
	require.NoError(t, w.WriterConfig().ApplyMap(map[string]any{"mark_translated_state": "needs_review"}))
	var buf bytes.Buffer
	require.NoError(t, w.SetOutputWriter(&buf))
	w.SetLocale("de")
	require.NoError(t, w.Write(t.Context(), testutil.PartsToChannel(parts)))
	assert.Equal(t, 2, bytes.Count(buf.Bytes(), []byte("\"needs_review\"")), "the two forms of the source")
	assert.Equal(t, 6, bytes.Count(buf.Bytes(), []byte("\"translated\"")), "the other languages keep their state")
}

// A catalog built from blocks alone holds the source and the translation.
func TestWriter_AddsALanguageWithoutAnOriginal(t *testing.T) {
	block := func(lang string) *model.Part {
		b := model.NewBlock("save/"+lang, "Save")
		b.SourceLocale = "en"
		for k, v := range map[string]string{"key": "save", "lang": lang, "kind": "stringUnit"} {
			b.Properties["xcstrings."+k] = v
		}
		b.SetTargetText("pt-BR", "Salvar")
		return &model.Part{Type: model.PartBlock, Resource: b}
	}
	en, pt := leaf("en", "translated", "Save"), leaf("pt-BR", "translated", "Salvar")
	want := catalog(entry("save", en+",\n"+pt) + "\n")
	assert.Equal(t, want, string(writeParts(t, []*model.Part{block("en")}, "pt-BR")))
	// The block of the language's own leaf holds it already, in any spelling.
	assert.Equal(t, catalog(entry("save", pt)+"\n"), string(writeParts(t, []*model.Part{block("pt-BR")}, "pt-br")))
}
