package xcstrings_test

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// oneLine is an entry on one line, with braces in its comment.
func oneLine(key, localizations string) string {
	return `    "` + key + `" : { "comment" : "a \"}\" in a comment", "localizations" : { ` + localizations + " } }\n"
}

// unit is what a plural category or a device holds, on one line.
func unit(state, value string) string {
	return `{ "stringUnit" : { "state" : "` + state + `", "value" : "` + value + `" } }`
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
		"%arg photo": "%arg Foto", "%arg photos": "%arg Fotos", "%#@n@ here": "%#@n@ hier",
	}
	czech := `"cs" : { "variations" : { "plural" : { "few" : { "stringUnit" : { "state" : "translated", "value" : "%d položky" } }, ` +
		`"one" : { "stringUnit" : { "state" : "translated", "value" : "%d položka" } } } } }`
	plural := func(lang, one, state, other string) string {
		return `"` + lang + `" : { "variations" : { "plural" : { "one" : ` + unit("translated", one) + `, "other" : ` + unit(state, other) + ` } } }`
	}
	photos := func(lang, whole, one, other string) string {
		return `"` + lang + `" : { "stringUnit" : { "state" : "translated", "value" : "` + whole + `" }, ` +
			`"substitutions" : { "n" : { "argNum" : 2, "formatSpecifier" : "lld", ` +
			`"variations" : { "plural" : { "one" : ` + unit("translated", one) + `, "other" : ` + unit("translated", other) + ` } } } } }`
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
			want: oneLine("n", czech+", "+
				`"de" : { "variations" : { "plural" : { "few" : `+unit("translated", "%d Objekte")+`, "one" : `+unit("translated", "%d Objekt")+
				`, "other" : `+unit("translated", "%d Objekte")+` } } }, `+plural("en", "%d item", "translated", "%d items")),
		},
		// An app shows nothing for an empty form, and "other" for a missing one.
		"with the form other left empty": {
			lang: "de",
			in:   oneLine("n", plural("en", "%d item", "translated", "All of them")),
			want: oneLine("n", plural("de", "%d Objekt", "new", "")+", "+plural("en", "%d item", "translated", "All of them")),
		},
		"without another form nobody translated": {
			lang: "de",
			in:   oneLine("n", plural("en", "Just the one", "translated", "%d items")),
			want: oneLine("n", `"de" : { "variations" : { "plural" : { "other" : `+unit("translated", "%d Objekte")+" } } }, "+
				plural("en", "Just the one", "translated", "%d items")),
		},
		"with the arguments of a substitution": {
			lang: "de",
			in:   oneLine("p", photos("en", "%#@n@ here", "%arg photo", "%arg photos")),
			want: oneLine("p", photos("de", "%#@n@ hier", "%arg Foto", "%arg Fotos")+", "+photos("en", "%#@n@ here", "%arg photo", "%arg photos")),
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
	assert.Equal(t, 4, bytes.Count(buf.Bytes(), []byte("\"needs_review\"")), "a form for each text of the string")
	assert.Equal(t, 6, bytes.Count(buf.Bytes(), []byte("\"translated\"")), "the other languages keep their state")
}

// A catalog built from blocks alone holds the source and the translation.
func TestWriter_AddsALanguageWithoutAnOriginal(t *testing.T) {
	var parts []*model.Part
	for _, words := range [][]string{{"save", "stringUnit", "", "Save", "Salvar"}, {"n", "plural", "one", "%d item", "%d item"}, {"n", "plural", "other", "%d items", "%d itens"}} {
		b := model.NewBlock(words[0]+words[2], words[3])
		b.SourceLocale = "en"
		for i, name := range []string{"key", "kind", "category"} {
			b.Properties["xcstrings."+name] = words[i]
		}
		b.Properties["xcstrings.lang"] = "en"
		b.SetTargetText("pt-BR", words[4])
		parts = append(parts, &model.Part{Type: model.PartBlock, Resource: b})
	}
	got := string(writeParts(t, parts, "pt-BR"))
	assert.Contains(t, got, entry("save", leaf("en", "translated", "Save")+",\n"+leaf("pt-BR", "translated", "Salvar")))
	fixture, err := os.ReadFile(filepath.Join("testdata", "plural.xcstrings"))
	require.NoError(t, err)
	// The forms are laid out as Xcode lays them out.
	_, english, _ := strings.Cut(string(fixture), `        "en" : {`)
	english, _, _ = strings.Cut(english, "\n        }")
	english = strings.NewReplacer("%lld item selected", "%d item", "%lld items selected", "%d items").Replace(english)
	assert.Contains(t, got, `        "en" : {`+english)

	again := testutil.CollectBlocks(t, readString(t, got))
	require.Len(t, again, 3)
	for _, b := range again {
		assert.True(t, b.HasTarget("pt-BR"), b.Name)
	}
}

// readString reads a catalog held in memory.
func readString(t *testing.T, doc string) <-chan model.PartResult {
	t.Helper()
	r := xcstrings.NewReader()
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(doc, model.LocaleEnglish)))
	t.Cleanup(func() { r.Close() })
	return r.Read(t.Context())
}

// A language the entry has gets the texts it lacks, and keeps the others with
// the state they are in.
func TestWriter_FillsALanguageTheEntryHas(t *testing.T) {
	words := map[string]string{"Save": "Sichern", "%d item": "%d Objekt", "%d items": "%d Objekte", "%arg photo": "%arg Foto", "Tap": "Tippen"}
	english := `"en" : { "variations" : { "plural" : { "one" : ` + unit("translated", "%d item") + `, "other" : ` + unit("translated", "%d items") + " } } }"
	forms := func(lang, forms string) string {
		return `"` + lang + `" : { "variations" : { "plural" : { ` + forms + " } } }"
	}
	plain := func(lang, state, value string) string {
		return `"` + lang + `" : ` + unit(state, value)
	}
	for name, tc := range map[string]struct{ in, want string }{
		"an empty value": {
			in:   entry("save", leaf("de", "new", "")+",\n"+leaf("en", "translated", "Save")),
			want: entry("save", leaf("de", "translated", "Sichern")+",\n"+leaf("en", "translated", "Save")),
		},
		"a value somebody wrote": {
			in:   entry("save", leaf("de", "needs_review", "Speichern")+",\n"+leaf("en", "translated", "Save")),
			want: entry("save", leaf("de", "needs_review", "Speichern")+",\n"+leaf("en", "translated", "Save")),
		},
		"an empty list of languages": {
			in:   "    \"Save\" : {\n      \"localizations\" : {\n\n      }\n    }",
			want: entry("Save", leaf("de", "translated", "Sichern")),
		},
		"a localization without a value": {
			in:   oneLine("save", `"de" : { }, `+plain("en", "translated", "Save")),
			want: oneLine("save", plain("de", "translated", "Sichern")+", "+plain("en", "translated", "Save")),
		},
		"a plural form it lacks": {
			in:   oneLine("n", forms("de", `"other" : `+unit("needs_review", "%d Dinge"))+", "+english),
			want: oneLine("n", forms("de", `"one" : `+unit("translated", "%d Objekt")+`, "other" : `+unit("needs_review", "%d Dinge"))+", "+english),
		},
		"an empty plural form": {
			in: oneLine("n", forms("de", `"one" : `+unit("translated", "Ein Ding")+`, "other" : `+unit("new", ""))+", "+english),
			want: oneLine("n", forms("de", `"one" : `+unit("translated", "Ein Ding")+`, "other" : `+unit("translated", "%d Objekte"))+
				", "+english),
		},
		// The one string was the translation of every form, so it is the one for
		// the rest.
		"a plural form where it has one string": {
			in: oneLine("n", plain("de", "needs_review", "%d Dinge")+", "+english),
			want: oneLine("n", forms("de", `"one" : `+unit("translated", "%d Objekt")+`, "other" : `+unit("needs_review", "%d Dinge"))+
				", "+english),
		},
		"the string where it has plural forms": {
			in:   oneLine("%d items", forms("de", `"one" : `+unit("translated", "Ein Ding")+`, "other" : `+unit("new", ""))),
			want: oneLine("%d items", forms("de", `"one" : `+unit("translated", "Ein Ding")+`, "other" : `+unit("translated", "%d Objekte"))),
		},
		"the string where it has the forms of two devices": {
			in: oneLine("Tap", `"de" : { "variations" : { "device" : { "mac" : `+unit("translated", "Klicken")+` } } }, `+plain("en", "translated", "Tap")),
			want: oneLine("Tap", `"de" : { "variations" : { "device" : { "mac" : `+unit("translated", "Klicken")+`, "other" : `+
				unit("translated", "Tippen")+` } } }, `+plain("en", "translated", "Tap")),
		},
		"an argument it lacks": {
			in: oneLine("p", plain("de", "translated", "Fotos")+`, "en" : { "stringUnit" : { "state" : "translated", "value" : "%#@n@" }, `+
				`"substitutions" : { "n" : { "argNum" : 1, "formatSpecifier" : "lld", "variations" : { "plural" : { "one" : `+
				unit("translated", "%arg photo")+`, "other" : `+unit("translated", "%arg photos")+` } } } } }`),
			want: oneLine("p", `"de" : { "stringUnit" : { "state" : "translated", "value" : "Fotos" }, `+
				`"substitutions" : { "n" : { "argNum" : 1, "formatSpecifier" : "lld", "variations" : { "plural" : { "one" : `+
				unit("translated", "%arg Foto")+`, "other" : `+unit("new", "")+` } } } } }, `+
				`"en" : { "stringUnit" : { "state" : "translated", "value" : "%#@n@" }, `+
				`"substitutions" : { "n" : { "argNum" : 1, "formatSpecifier" : "lld", "variations" : { "plural" : { "one" : `+
				unit("translated", "%arg photo")+`, "other" : `+unit("translated", "%arg photos")+` } } } } }`),
		},
	} {
		t.Run(name, func(t *testing.T) {
			for way, got := range translated(t, catalog(tc.in+"\n"), "de", words) {
				assert.Equal(t, catalog(tc.want+"\n"), got, "written from the %s", way)
			}
		})
	}
}

// A form added to a string gets the layout of the document, whatever it is.
func TestWriter_LaysAFormOutLikeTheDocument(t *testing.T) {
	english := `"en" : { "variations" : { "plural" : { "one" : ` + unit("translated", "%d item") + `, "other" : ` + unit("translated", "%d items") + " } } }"
	doc := catalog(oneLine("n", `"de" : `+unit("needs_review", "%d Dinge")+", "+english))
	var tree any
	require.NoError(t, json.Unmarshal([]byte(doc), &tree))
	for name, lay := range map[string]func() ([]byte, error){
		"on one line": func() ([]byte, error) { return json.Marshal(tree) },
		"with tabs":   func() ([]byte, error) { return json.MarshalIndent(tree, "", "\t") },
		"with spaces": func() ([]byte, error) { return json.MarshalIndent(tree, "", "    ") },
	} {
		t.Run(name, func(t *testing.T) {
			in, err := lay()
			require.NoError(t, err)
			got := translated(t, string(in), "de", map[string]string{"%d item": "%d Objekt"})["original"]
			var want any
			require.NoError(t, json.Unmarshal([]byte(got), &want))
			again, err := json.Marshal(want)
			require.NoError(t, err)
			require.Contains(t, string(again), "%d Objekt")
			// The document laid out again is the document as it is.
			tree = want
			laid, err := lay()
			require.NoError(t, err)
			assert.Equal(t, string(laid), got)
			require.NoError(t, json.Unmarshal([]byte(doc), &tree))
		})
	}
}

// Xcode builds a string by plural or by device and drops the other, and does
// not build one that varies and has arguments. A text that would need that is
// refused by name.
func TestWriter_RefusesAFormXcodeWouldDrop(t *testing.T) {
	english := `"en" : { "variations" : { "plural" : { "one" : ` + unit("translated", "%d item") + `, "other" : ` + unit("translated", "%d items") + " } } }"
	for name, tc := range map[string]struct{ german, reason string }{
		"a plural of a string that varies by device": {
			german: `"de" : { "variations" : { "device" : { "mac" : ` + unit("translated", "%d Dinge") + " } } }",
			reason: "varies by device",
		},
		"a plural of a string with arguments": {
			german: `"de" : { "stringUnit" : { "state" : "translated", "value" : "%#@n@" }, "substitutions" : { "n" : { "variations" : { "plural" : { "other" : ` +
				unit("translated", "%arg Dinge") + " } } } } }",
			reason: "has arguments",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var parts []*model.Part
			for res := range readString(t, catalog(oneLine("n", tc.german+", "+english))) {
				require.NoError(t, res.Error)
				if b, ok := res.Part.Resource.(*model.Block); ok && b.Name == "n/en/one" {
					b.SetTargetText("de", "%d Ding")
				}
				parts = append(parts, res.Part)
			}
			w := xcstrings.NewWriter()
			require.NoError(t, w.SetOutputWriter(&bytes.Buffer{}))
			err := w.Write(t.Context(), testutil.PartsToChannel(parts))
			refusal, ok := format.AsBlockRefusal(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, "tu1", refusal.BlockID)
			assert.Equal(t, model.LocaleID("de"), refusal.Locale)
			assert.ErrorContains(t, refusal.Reason, tc.reason)
		})
	}
}

// A translation taken off a block leaves the file, so the app shows the form for
// the rest or the source, and not an empty string.
func TestWriter_RemovesATranslation(t *testing.T) {
	forms := func(lang, forms string) string {
		return `"` + lang + `" : { "variations" : { "plural" : { ` + forms + " } } }"
	}
	english := forms("en", `"one" : `+unit("translated", "%d item")+`, "other" : `+unit("translated", "%d items"))
	german := forms("de", `"one" : `+unit("translated", "%d Objekt")+`, "other" : `+unit("translated", "%d Objekte"))
	french := `"fr" : ` + unit("needs_review", "%d objets")
	// A merge by hand can leave a language in the file twice.
	twice := func(second string) string {
		return german + ", " + english + ", " + french + ", " + forms("de", second)
	}
	stays := `"one" : ` + unit("new", "Ein Objekt")
	for name, tc := range map[string]struct {
		in   string
		of   []string
		want string
	}{
		"the forms of a language that is there twice": {in: twice(`"few" : ` + unit("new", "%d")), of: []string{"n/en/one", "n/en/other", "n/en/few"}, want: english + ", " + french},
		"a form that is there twice": {in: twice(stays), of: []string{"n/en/one"},
			want: forms("de", `"other" : `+unit("translated", "%d Objekte")) + ", " + english + ", " + french + ", " + forms("de", stays)},
		"one of its forms":      {of: []string{"n/en/one"}, want: forms("de", `"other" : `+unit("translated", "%d Objekte")) + ", " + english + ", " + french},
		"the form for the rest": {of: []string{"n/en/other"}, want: forms("de", `"one" : `+unit("translated", "%d Objekt")+`, "other" : `+unit("new", "")) + ", " + english + ", " + french},
		"every form":            {of: []string{"n/en/one", "n/en/other"}, want: english + ", " + french},
	} {
		t.Run(name, func(t *testing.T) {
			var parts []*model.Part
			in := catalog(oneLine("n", cmp.Or(tc.in, german+", "+english+", "+french)))
			for res := range readString(t, in) {
				require.NoError(t, res.Error)
				if b, ok := res.Part.Resource.(*model.Block); ok && slices.Contains(tc.of, b.Name) {
					require.True(t, b.RemoveEdition(model.Variant("de")))
				}
				parts = append(parts, res.Part)
			}
			assert.Equal(t, catalog(oneLine("n", tc.want)), string(writeParts(t, parts, "de")))
		})
	}
}

// untouched is a catalog as Xcode writes it before anybody translates: a string
// is its key, and an empty object.
const untouched = `{
  "sourceLanguage" : "en",
  "strings" : {
    "" : {

    },
    "%lld items" : {

    },
    "Gone" : {
      "extractionState" : "stale"
    },
    "Kapi" : {
      "shouldTranslate" : false
    },
    "Welcome" : {
      "comment" : "On the first screen"
    }
  },
  "version" : "1.0"
}`

// Every string of a new app is offered, and one nobody has translated stays as
// Xcode wrote it.
func TestStringsNobodyHasTranslated(t *testing.T) {
	offered := map[string]bool{}
	for _, b := range testutil.CollectBlocks(t, readString(t, untouched)) {
		offered[b.Name+" "+b.Properties["xcstrings.extractionState"]] = b.Translatable
	}
	assert.Equal(t, map[string]bool{"%lld items/en ": true, "Gone/en stale": true, "Kapi/en ": false, "Welcome/en ": true}, offered)

	for way, got := range translated(t, untouched, "de", nil) {
		assert.Equal(t, untouched, got, way)
	}
	german := func(indent, value string) string {
		return indent + "\"localizations\" : {\n" + leaf("de", "translated", value) + "\n      }\n    }"
	}
	want := strings.Replace(untouched, "\"%lld items\" : {\n\n    }", "\"%lld items\" : {\n"+german("      ", "%lld Objekte"), 1)
	want = strings.Replace(want, "\"On the first screen\"\n    }", "\"On the first screen\",\n"+german("      ", "Willkommen"), 1)
	for way, got := range translated(t, untouched, "de", map[string]string{"%lld items": "%lld Objekte", "Welcome": "Willkommen"}) {
		assert.Equal(t, want, got, way)
	}

	// The same without lines, with tabs, and where null stands for the language.
	for in, want := range map[string]string{
		`{"strings":{"Hi":{"localizations":{"de":null}}}}`:                    `{"strings":{"Hi":{"localizations":{"de":{"stringUnit":{"state":"translated","value":"Hallo"}}}}}}`,
		`{"sourceLanguage":"en","strings":{"Hi":{},"No":{}},"version":"1.0"}`: `{"sourceLanguage":"en","strings":{"Hi":{"localizations":{"de":{"stringUnit":{"state":"translated","value":"Hallo"}}}},"No":{}},"version":"1.0"}`,
		"{\n\t\"strings\": {\n\t\t\"Hi\": {}\n\t}\n}": "{\n\t\"strings\": {\n\t\t\"Hi\": {\n\t\t\t\"localizations\": {\n\t\t\t\t\"de\": {\n\t\t\t\t\t\"stringUnit\": {\n" +
			"\t\t\t\t\t\t\"state\": \"translated\",\n\t\t\t\t\t\t\"value\": \"Hallo\"\n\t\t\t\t\t}\n\t\t\t\t}\n\t\t\t}\n\t\t}\n\t}\n}",
	} {
		for way, got := range translated(t, in, "de", map[string]string{"Hi": "Hallo"}) {
			assert.Equal(t, want, got, way)
		}
	}
}

// The state of a translation belongs to its language. What a person marked for
// review comes in as a translation nobody approved, and a correction leaves the
// state as it was.
func TestStatePerLanguage(t *testing.T) {
	var values []string
	langs := map[model.LocaleID]string{"da": "new", "de": "needs_review", "fr": "stale", "nb": "translated"}
	for _, lang := range []model.LocaleID{"da", "de", "en", "fr", "nb"} {
		values = append(values, leaf(string(lang), cmp.Or(langs[lang], "translated"), "Save "+string(lang)))
	}
	doc := catalog(entry("save", strings.Join(values, ",\n")) + "\n")
	parts := make([]*model.Part, 0, 3)
	for res := range readString(t, doc) {
		require.NoError(t, res.Error)
		parts = append(parts, res.Part)
	}
	blocks := testutil.FilterBlocks(parts)
	require.Len(t, blocks, 1)
	b := blocks[0]
	assert.Equal(t, "save/en", b.Name)
	assert.Equal(t, "translated", b.Properties["state"])
	want := doc
	for lang, state := range langs {
		ed, ok := b.Edition(model.Variant(lang))
		require.True(t, ok, lang)
		assert.Equal(t, state, b.Properties["@xcstrings.state."+string(lang)])
		assert.Empty(t, ed.Status, "%s is nobody's approval", state)
		assert.Empty(t, ed.Origin, state)
		b.SetTargetText(lang, "Corrected "+string(lang))
		want = strings.Replace(want, "Save "+string(lang), "Corrected "+string(lang), 1)
	}
	assert.Equal(t, want, string(writeParts(t, parts, "de")), "each value has its correction, and the state it had")
}

// A change of a translation leaves the identity of the original as it was, and
// an entry whose source stands under its key has the one name the source text
// has once Xcode writes it out.
func TestOriginalKeepsItsIdentity(t *testing.T) {
	block := func(doc string) *model.Block {
		blocks := testutil.CollectBlocks(t, readString(t, doc))
		require.Len(t, blocks, 1)
		return blocks[0]
	}
	hash := func(b *model.Block) string { return model.ComputeContextHash(b.Name, b.Type, b.Properties) }
	en := leaf("en", "translated", "Save")
	alone := block(catalog(entry("save", en)))
	assert.Equal(t, "save/en", alone.Name)
	for _, german := range []string{leaf("de", "new", ""), leaf("de", "translated", "Sichern"), leaf("de", "needs_review", "Speichern")} {
		assert.Equal(t, hash(alone), hash(block(catalog(entry("save", german+",\n"+en)))), german)
	}
	assert.Equal(t, "Save/en", block(catalog(entry("Save", leaf("de", "translated", "Sichern")))).Name)
	assert.Equal(t, "Save/en", block(catalog(entry("Save", leaf("de", "translated", "Sichern")+",\n"+en))).Name)
}

// A string marked as one not to translate is not offered, in any of its forms,
// and stays in the file as it is.
func TestShouldNotTranslate(t *testing.T) {
	in := catalog("    \"brand\" : {\n      \"shouldTranslate\" : false,\n      \"localizations\" : {\n" +
		leaf("de", "translated", "Kapi") + ",\n" + leaf("en", "translated", "kapi") + "\n      }\n    },\n" +
		entry("save", leaf("en", "translated", "Save")) + "\n")
	for _, surfaced := range []bool{true, false} {
		r := xcstrings.NewReader()
		require.NoError(t, r.Config().ApplyMap(map[string]any{"extract_non_translatable_content": surfaced}))
		require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(in, model.LocaleEnglish)))
		parts := testutil.CollectParts(t, r.Read(t.Context()))
		require.NoError(t, r.Close())
		offered := map[string]bool{}
		for _, b := range testutil.FilterBlocks(parts) {
			offered[b.Name] = b.Translatable
		}
		want := map[string]bool{"save/en": true}
		if surfaced {
			want["brand/en"] = false
		}
		assert.Equal(t, want, offered)
		assert.Equal(t, in, string(writeParts(t, parts, "de")))
	}
}

// A source text that stands only under its key gets a value of its own when
// somebody changes it, because the key is what the app asks for.
func TestWriter_AddsAChangedSource(t *testing.T) {
	var parts []*model.Part
	for res := range readString(t, catalog(entry("Close", leaf("de", "translated", "Schließen"))+"\n")) {
		require.NoError(t, res.Error)
		if b, ok := res.Part.Resource.(*model.Block); ok {
			b.SetSourceText("Close window")
		}
		parts = append(parts, res.Part)
	}
	assert.Equal(t, catalog(entry("Close", leaf("de", "translated", "Schließen")+",\n"+leaf("en", "translated", "Close window"))+"\n"),
		string(writeParts(t, parts, "")))
}

// A variation inside a variation is one text of the source, and stays as it is
// where only another language has it.
func TestVariationInsideAVariation(t *testing.T) {
	nested := func(lang, one, other string) string {
		return `"` + lang + `" : { "variations" : { "device" : { "mac" : { "variations" : { "plural" : { "one" : ` + unit("translated", one) +
			`, "other" : ` + unit("translated", other) + ` } } }, "other" : ` + unit("translated", other) + " } } }"
	}
	words := map[string]string{"%d item": "%d Objekt", "%d items": "%d Objekte"}
	in := oneLine("n", nested("en", "%d item", "%d items"))
	for way, got := range translated(t, catalog(in), "de", words) {
		assert.Equal(t, catalog(oneLine("n", nested("de", "%d Objekt", "%d Objekte")+", "+nested("en", "%d item", "%d items"))), got, way)
	}
	var names []string
	for _, b := range testutil.CollectBlocks(t, readString(t, catalog(oneLine("n", nested("ko", "a", "b"))))) {
		names = append(names, b.Name)
	}
	assert.Equal(t, []string{"n/en"}, names)
}
