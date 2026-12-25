package connector

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/registry"
)

// uploaded reads a file as an upload does and answers it as the project holds
// it, with into's translation of each text to translate. A nil into reads the
// file as the translation into locale.
func uploaded(t *testing.T, reg *registry.FormatRegistry, name string, data []byte, locale model.LocaleID, into func(b *model.Block) []model.Run) (platconn.DocumentTranslation, []*model.Block, error) {
	t.Helper()
	id, err := reg.Detect(name, registry.DetectOptions{
		Content: func() (io.ReadSeeker, error) { return bytes.NewReader(data), nil },
	})
	if err != nil {
		return platconn.DocumentTranslation{}, nil, err
	}
	reader, err := reg.NewReader(id)
	if err != nil {
		return platconn.DocumentTranslation{}, nil, err
	}
	defer reader.Close()
	project.WireReadSkeleton(reg, string(id), reader)
	doc := platconn.DocumentTranslation{
		Source: name, Path: name + "." + string(locale), Format: string(id), Locale: locale, SourceLocale: "en", Ordered: true,
	}
	w := &translationWrite{docs: []platconn.DocumentTranslation{doc}, format: id}
	if into != nil {
		w.from = name // an upload is read for no language
	}
	_, blocks, _, err := readDocument(t.Context(), reader, w, name, data)
	if err != nil {
		return doc, nil, err
	}
	document := reconcile.Document{Path: name, Blocks: blocks, Keyed: reg.NamesBlocksByKey(id)}
	for _, r := range document.Resolve(name, nil) {
		id := model.ComputeIdentity(r.Block)
		text := platconn.TranslatedText{
			Key: r.Key, ContentHash: id.ContentHash, ContextHash: id.ContextHash,
			Codes: edit.CodesOnly(r.Block.SourceRuns()), Name: r.Block.Name,
		}
		if r.Block.Translatable && into != nil {
			text.Translation, text.Current = into(r.Block), true
		}
		doc.Texts = append(doc.Texts, text)
	}
	return doc, blocks, nil
}

func allFormats(t *testing.T) *registry.FormatRegistry {
	t.Helper()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	return reg
}

const mark = "¤"

func marked(b *model.Block) []model.Run {
	return append([]model.Run{model.TextR(mark)}, b.SourceRuns()...)
}

// Every sample file the formats keep, uploaded and given again as it was, gets
// the translation of each of its texts, and nothing else in it moves.
func TestTranslateFileOfEveryFormat(t *testing.T) {
	reg := allFormats(t)
	root := filepath.Join("..", "..", "core", "formats")
	// The structure of this catalog takes no plural in a new language.
	refused := map[string]bool{"xcstringseditor_variations.xcstrings": true}
	// The file divides its text into segments, and a translation of the whole
	// text doesn't say which words belong to which.
	refused["DifferentCTypes.xlf"] = true
	// The mark in front of a definition's label is another definition.
	labels := map[string]bool{"image-alt.md": true, "reference-definitions.md": true}
	seen := map[string]int{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.Contains(filepath.ToSlash(path), "/testdata/") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name := filepath.Base(path)
		doc, blocks, err := uploaded(t, reg, name, data, "nb", marked)
		asked := slices.DeleteFunc(slices.Clone(blocks), func(b *model.Block) bool { return !b.AsksForTranslation() })
		if err != nil || len(asked) == 0 || !WritesIntoFile(reg, registry.FormatID(doc.Format)) {
			return nil //nolint:nilerr // an upload doesn't take this one
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out, err := TranslateFile(t.Context(), reg, doc, data)
		if refused[name] {
			bad, ok := errors.AsType[*FileError](err)
			assert.True(t, ok && bad.Read, rel)
			return nil
		}
		if !assert.NoError(t, err, rel) {
			return nil
		}
		assert.Equal(t, []int{len(asked), len(asked), 0}, []int{out.Texts, out.Known, len(out.Missing)}, rel)
		if out.LeftOut == platconn.LeftOutOtherLanguage {
			assert.Contains(t, []string{"xliff", "xliff2"}, doc.Format, "%s holds another language", rel)
			assert.Nil(t, out.Content, rel)
			return nil
		}
		assert.Equal(t, len(asked), out.Translated, rel)
		seen[doc.Format]++
		if labels[name] || doc.Format == "po" {
			return nil // a PO file without a header doesn't say its language
		}

		_, back, err := uploaded(t, reg, name, out.Content, "nb", nil)
		if !assert.NoError(t, err, rel) || !assert.Len(t, back, len(blocks), rel) {
			return nil
		}
		for i, b := range back {
			if !b.Translatable {
				continue // a spreadsheet names a table's column after its cell
			}
			got, want := b.TargetText("nb"), mark+blocks[i].SourceText()
			if got == "" {
				got = b.SourceText()
			}
			// A line break inside an HTML attribute reads as a space.
			if strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(want), " ") {
				assert.Equal(t, want, got, rel)
				return nil
			}
		}
		return nil
	}))
	for _, format := range []string{"json", "yaml", "html", "markdown", "openxml", "odf", "epub", "po", "androidxml", "applestrings", "xcstrings", "resx", "csv", "srt"} {
		assert.Positive(t, seen[format], format)
	}
}

const guide = "# Bikes\n\nRent a bike in the harbour.\n\nOpen every day.\n\nOpen every day.\n\nAsk at the desk.\n"

func inNorwegian(b *model.Block) []model.Run {
	return []model.Run{model.TextR(map[string]string{
		"Bikes": "Sykler", "Rent a bike in the harbour.": "Lei en sykkel i havna.",
		"Open every day.": "Åpent hver dag.", "Ask at the desk.": "Spør i skranken.",
	}[b.SourceText()])}
}

func TestTranslateFileComparesTheTexts(t *testing.T) {
	reg := allFormats(t)
	doc, _, err := uploaded(t, reg, "guide.md", []byte(guide), "nb", inNorwegian)
	require.NoError(t, err)

	cases := map[string]struct {
		file string
		want TranslatedFile
		text string
	}{
		"the same file": {
			file: guide,
			want: TranslatedFile{Texts: 5, Known: 5, Translated: 5},
			text: "# Sykler\n\nLei en sykkel i havna.\n\nÅpent hver dag.\n\nÅpent hver dag.\n\nSpør i skranken.\n",
		},
		"one text changed": {
			file: strings.Replace(guide, "harbour", "station", 1),
			want: TranslatedFile{Texts: 5, Known: 4, Translated: 4, Missing: []string{doc.Texts[1].Key}},
			text: "# Sykler\n\nRent a bike in the station.\n\nÅpent hver dag.\n\nÅpent hver dag.\n\nSpør i skranken.\n",
		},
		"one text more": {
			file: guide + "\nBring a helmet.\n",
			want: TranslatedFile{Texts: 6, Known: 5, Translated: 5},
			text: "# Sykler\n\nLei en sykkel i havna.\n\nÅpent hver dag.\n\nÅpent hver dag.\n\nSpør i skranken.\n\nBring a helmet.\n",
		},
		"two texts fewer": {
			file: "# Bikes\n\nOpen every day.\n\nOpen every day.\n",
			want: TranslatedFile{Texts: 3, Known: 3, Translated: 3, Missing: []string{doc.Texts[1].Key, doc.Texts[4].Key}},
			text: "# Sykler\n\nÅpent hver dag.\n\nÅpent hver dag.\n",
		},
		"another file": {
			file: "# Boats\n\nRent a boat.\n",
			want: TranslatedFile{Texts: 2, Missing: keysOf(doc), LeftOut: platconn.LeftOutOtherText},
		},
		"an empty file": {want: TranslatedFile{Missing: keysOf(doc), LeftOut: platconn.LeftOutOtherText}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := TranslateFile(t.Context(), reg, doc, []byte(tc.file))
			require.NoError(t, err)
			assert.Equal(t, tc.text, string(got.Content))
			got.Content = nil
			assert.Equal(t, tc.want, got)
		})
	}
}

func keysOf(doc platconn.DocumentTranslation) []string {
	out := make([]string, len(doc.Texts))
	for i, t := range doc.Texts {
		out[i] = t.Key
	}
	return out
}

// A text without a translation keeps its language, and a document without any
// gives no file.
func TestTranslateFileWithTextsLeft(t *testing.T) {
	reg := allFormats(t)
	doc, _, err := uploaded(t, reg, "guide.md", []byte(guide), "nb", inNorwegian)
	require.NoError(t, err)
	doc.Texts[4].Translation = nil
	got, err := TranslateFile(t.Context(), reg, doc, []byte(guide))
	require.NoError(t, err)
	assert.Equal(t, []int{5, 5, 4}, []int{got.Texts, got.Known, got.Translated})
	assert.Contains(t, string(got.Content), "Lei en sykkel")
	assert.Contains(t, string(got.Content), "Ask at the desk.")

	for i := range doc.Texts {
		doc.Texts[i].Translation = nil
	}
	got, err = TranslateFile(t.Context(), reg, doc, []byte(guide))
	require.NoError(t, err)
	assert.Equal(t, TranslatedFile{Texts: 5, Known: 5}, got)
}

// An empty original has nothing to translate, so it counts for nothing. What
// somebody gave it in a language is written all the same.
func TestTranslateFileWithAnEmptyOriginal(t *testing.T) {
	const file = `{"title": "Bikes", "suffix": ""}`
	reg := allFormats(t)
	for given, want := range map[string]string{"": "", "kr": "kr"} {
		doc, _, err := uploaded(t, reg, "app.json", []byte(file), "nb", func(b *model.Block) []model.Run {
			if b.AsksForTranslation() {
				return inNorwegian(b)
			}
			if given == "" {
				return nil
			}
			return []model.Run{model.TextR(given)}
		})
		require.NoError(t, err)
		require.Len(t, doc.Texts, 2)
		got, err := TranslateFile(t.Context(), reg, doc, []byte(file))
		require.NoError(t, err)
		assert.Equal(t, `{"title": "Sykler", "suffix": "`+want+`"}`, string(got.Content))
		got.Content = nil
		assert.Equal(t, TranslatedFile{Texts: 1, Known: 1, Translated: 1}, got)
	}
}

// A text that the author has since marked as not for translation keeps its words.
func TestTranslateFileWithATextNotForTranslation(t *testing.T) {
	const file = `<resources>
    <string name="title">Bikes</string>
    <string name="hours">Open every day.</string>
</resources>
`
	reg := allFormats(t)
	doc, _, err := uploaded(t, reg, "res/values/strings.xml", []byte(file), "nb", inNorwegian)
	require.NoError(t, err)
	now := strings.Replace(file, `"title"`, `"title" translatable="false"`, 1)
	got, err := TranslateFile(t.Context(), reg, doc, []byte(now))
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(now, "Open every day.", "Åpent hver dag.", 1), string(got.Content))
	got.Content, got.Missing = nil, nil
	assert.Equal(t, TranslatedFile{Texts: 1, Known: 1, Translated: 1}, got)
}

// A bilingual file is for one language. A file of another one is refused
// before a translation goes over those it holds.
func TestTranslateFileOfAnotherLanguage(t *testing.T) {
	reg := allFormats(t)
	file := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="a" source-language="en" target-language="fr" datatype="plaintext"><body>
    <trans-unit id="1"><source>Bikes</source><target>Vélos</target></trans-unit>
  </body></file>
</xliff>
`)
	for locale, want := range map[model.LocaleID]string{"fr": "¤Bikes", "nb": ""} {
		doc, _, err := uploaded(t, reg, "app.xlf", file, locale, marked)
		require.NoError(t, err)
		got, err := TranslateFile(t.Context(), reg, doc, file)
		require.NoError(t, err)
		assert.Equal(t, []int{1, 1}, []int{got.Texts, got.Known})
		if want == "" {
			assert.Equal(t, platconn.LeftOutOtherLanguage, got.LeftOut)
			assert.Nil(t, got.Content)
			continue
		}
		assert.Equal(t, strings.Replace(string(file), "Vélos", want, 1), string(got.Content))
	}
}

// A template names the language it is translated from, or none. The download is
// for the language asked for, and what stands beside a text in the template is
// no translation into it. A file that names the language keeps its spelling and
// the translations it holds.
func TestTranslateFileNamesItsLanguage(t *testing.T) {
	const catalog = `msgid ""
msgstr ""
"Language: LANG\n"
"Content-Type: text/plain; charset=UTF-8\n"

msgid "Bikes"
msgstr "Bikes"

msgid "Files"
msgstr "Akten"
`
	reg := allFormats(t)
	for named, want := range map[string][2]string{
		"en": {"nb", ""}, "": {"nb", ""}, "nb_NO": {"nb_NO", "Akten"},
	} {
		file := []byte(strings.Replace(catalog, "LANG", named, 1))
		doc, _, err := uploaded(t, reg, "app.po", file, "nb", func(b *model.Block) []model.Run {
			if b.SourceText() == "Files" {
				return nil
			}
			return inNorwegian(b)
		})
		require.NoError(t, err)
		got, err := TranslateFile(t.Context(), reg, doc, file)
		require.NoError(t, err)
		assert.Equal(t, strings.NewReplacer("LANG", want[0], `"Bikes"
msgstr "Bikes"`, `"Bikes"
msgstr "Sykler"`, "Akten", want[1]).Replace(catalog), string(got.Content), "named %q", named)
		assert.Equal(t, []int{2, 2, 1}, []int{got.Texts, got.Known, got.Translated})
	}

	// An empty file for another language is still that language's.
	for name := range bilingual {
		file := []byte(bilingualFile(name, "de", ""))
		doc, _, err := uploaded(t, reg, name, file, "nb", marked)
		require.NoError(t, err)
		got, err := TranslateFile(t.Context(), reg, doc, file)
		require.NoError(t, err)
		assert.Equal(t, TranslatedFile{Texts: 1, Known: 1, LeftOut: platconn.LeftOutOtherLanguage}, got, name)
	}

	for name := range bilingual {
		spelled := "nb-NO"
		if name == "app.po" {
			spelled = "nb_NO"
		}
		for named, want := range map[string]string{"": "nb", "en": "nb", spelled: spelled} {
			file := []byte(bilingualFile(name, named, "Akten"))
			doc, _, err := uploaded(t, reg, name, file, "nb", func(*model.Block) []model.Run { return []model.Run{model.TextR("Filer")} })
			require.NoError(t, err)
			got, err := TranslateFile(t.Context(), reg, doc, file)
			require.NoError(t, err)
			assert.Equal(t, bilingualFile(name, want, "Filer"), string(got.Content), "%s named %q", name, named)
		}
	}
}

// A file with a byte order mark comes back in the encoding the mark names.
func TestTranslateFileKeepsTheEncoding(t *testing.T) {
	reg := allFormats(t)
	const strs = "\ufeff/* Title */\n\"title\" = \"Bikes\";\n"
	encode := func(s string) []byte {
		var out []byte
		for _, unit := range utf16.Encode([]rune(s)) {
			out = binary.LittleEndian.AppendUint16(out, unit)
		}
		return out
	}
	doc, _, err := uploaded(t, reg, "Localizable.strings", encode(strs), "nb", inNorwegian)
	require.NoError(t, err)
	got, err := TranslateFile(t.Context(), reg, doc, encode(strs))
	require.NoError(t, err)
	assert.Equal(t, encode(strings.Replace(strs, "Bikes", "Sykler", 1)), got.Content)
}

// An error says nothing of what is in the file.
func TestTranslateFileThatCannotBeRead(t *testing.T) {
	reg := allFormats(t)
	doc, _, err := uploaded(t, reg, "app.json", []byte(`{"title": "Bikes"}`), "nb", inNorwegian)
	require.NoError(t, err)
	_, err = TranslateFile(t.Context(), reg, doc, []byte(`{"title": "Secret plan" "next": 1}`))
	bad, ok := errors.AsType[*FileError](err)
	require.True(t, ok, "%v", err)
	assert.False(t, bad.Read)
	assert.Equal(t, "the file can't be read as a json document", err.Error())
	assert.NoError(t, errors.Unwrap(err))
}

func TestWritesIntoFile(t *testing.T) {
	reg := allFormats(t)
	for format, want := range map[registry.FormatID]bool{"openxml": true, "markdown": true, "doclang": false, "docling": false, "no-such": false} {
		assert.Equal(t, want, WritesIntoFile(reg, format), format)
	}
}
