package formats_test

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/safeio"
)

// oneLanguage are documents of each format whose files hold translations into
// one language, which %s names.
var oneLanguage = map[registry.FormatID]string{
	"xliff":  `<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2"><file original="a" source-language="en" datatype="plaintext"%s><body><trans-unit id="1"><source>Save</source><target>Sichern</target></trans-unit></body></file></xliff>`,
	"xliff2": `<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" version="2.0" srcLang="en"%s><file id="f"><unit id="1"><segment><source>Save</source><target>Sichern</target></segment></unit></file></xliff>`,
	"ts":     `<TS version="2.1" sourcelanguage="en"%s><context><name>A</name><message><source>Save</source><translation>Sichern</translation></message></context></TS>`,
	"po":     "msgid \"\"\nmsgstr \"\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n%s\nmsgid \"Save\"\nmsgstr \"Sichern\"\n",
}

func namedAs(id registry.FormatID, lang string) string {
	attr := map[registry.FormatID]string{"xliff": ` target-language="%s"`, "xliff2": ` trgLang="%s"`, "ts": ` language="%s"`, "po": "\"Language: %s\\n\"\n"}
	if lang != "" {
		lang = fmt.Sprintf(attr[id], lang)
	}
	return fmt.Sprintf(oneLanguage[id], lang)
}

// The language of a file that names it wins over the one a read asks for,
// unless both are one language in two spellings. With and without the skeleton
// a write needs, a translation is found under the same one.
func TestTranslationLanguage(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	for id := range oneLanguage {
		for _, tc := range []struct {
			named, asked string
			want         model.LocaleID
		}{
			{"de-DE", "de", "de"},
			{"de", "de-DE", "de-DE"},
			{"zh-CN", "zh-Hans", "zh-Hans"},
			{"de-DE", "", "de-DE"},
			{"", "de", "de"},
			{"pt-BR", "pt", "pt-BR"},
			{"no", "nb", "no"},
			{"de-AT", "de", "de-AT"},
			{"fr", "de", "fr"},
			{"en", "de", "de"}, // the source language, which nobody corrected
			{"en-US", "de", "de"},
		} {
			for _, skeleton := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s names %q, asked for %q, skeleton %v", id, tc.named, tc.asked, skeleton), func(t *testing.T) {
					body := namedAs(id, tc.named)
					reader, err := reg.NewReader(id)
					require.NoError(t, err)
					defer reader.Close()

					var named []model.LocaleID
					if tc.named != "" {
						named = []model.LocaleID{model.LocaleID(tc.named)}
					}
					got, err := format.NamedTranslationLanguages(reader, testutil.RawDocFromString(body, "en"))
					require.NoError(t, err)
					assert.Equal(t, named, got)

					if skeleton {
						writer, err := reg.NewWriter(id)
						require.NoError(t, err)
						store, err := format.NewWiredSkeleton(reader, writer)
						require.NoError(t, err)
						defer store.Close()
					}
					doc := testutil.RawDocFromString(body, "en")
					doc.TargetLocale = model.LocaleID(tc.asked)
					require.NoError(t, format.OpenDocument(t.Context(), reader, doc))
					blocks := testutil.CollectBlocks(t, reader.Read(t.Context()))
					require.Len(t, blocks, 1)
					assert.Equal(t, []model.LocaleID{model.NormalizeLocale(tc.want)}, blocks[0].TargetLocales())
					assert.Equal(t, "Sichern", blocks[0].TargetText(tc.want))
				})
			}
		}
	}
}

// read reads body, a file of format id with its source in English, as tell sets
// the document.
func read(t *testing.T, id registry.FormatID, body string, tell func(*model.RawDocument)) []*model.Block {
	t.Helper()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	reader, err := reg.NewReader(id)
	require.NoError(t, err)
	defer reader.Close()
	doc := testutil.RawDocFromString(body, "en")
	tell(doc)
	require.NoError(t, format.OpenDocument(t.Context(), reader, doc))
	return testutil.CollectBlocks(t, reader.Read(t.Context()))
}

// A file that names its source language is a copy of a template nobody
// corrected. What it holds is into the language asked for, except a target that
// repeats its source, and one of a template whose translations have a file of
// their own.
func TestTranslationLanguage_AFileThatNamesItsSourceLanguage(t *testing.T) {
	repeating := map[registry.FormatID]string{
		"xliff": `<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2"><file original="a" source-language="en" target-language="en" datatype="plaintext"><body>
<trans-unit id="1"><source>Save <g id="1">all</g></source><target>Save <g id="1">all</g></target></trans-unit>
<trans-unit id="2"><source>Open</source><seg-source><mrk mtype="seg" mid="1">Open</mrk></seg-source><target><mrk mtype="seg" mid="1">Open</mrk></target></trans-unit>
<trans-unit id="3"><source>Save <g id="1">all</g></source><target>Alle <g id="1">sichern</g></target></trans-unit></body></file></xliff>`,
		"xliff2": `<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" version="2.0" srcLang="en" trgLang="en"><file id="f">
<unit id="1"><segment><source>Save <pc id="1">all</pc></source><target>Save <pc id="1">all</pc></target></segment></unit>
<unit id="2"><segment id="a"><source>Open. </source></segment><segment id="b"><source>Close.</source><target>Close.</target></segment></unit>
<unit id="3"><segment><source>Save <pc id="1">all</pc></source><target>Alle <pc id="1">sichern</pc></target></segment></unit></file></xliff>`,
		"ts": `<TS version="2.1" sourcelanguage="en" language="en"><context><name>A</name>
<message><source>Save %1</source><translation>Save %1</translation></message>
<message numerus="yes"><source>%n file</source><translation>
<numerusform>%n file</numerusform>
<numerusform>%n file</numerusform>
</translation></message>
<message numerus="yes"><source>%n page</source><translation>
<numerusform>%n Seite</numerusform>
<numerusform>%n Seiten</numerusform>
</translation></message></context></TS>`,
		"po": "msgid \"\"\nmsgstr \"\"\n\"Language: en\\n\"\n\"Plural-Forms: nplurals=2; plural=(n != 1);\\n\"\n\n" +
			"msgid \"Save\"\nmsgstr \"Save\"\n\nmsgid \"%d file\"\nmsgid_plural \"%d files\"\nmsgstr[0] \"%d file\"\nmsgstr[1] \"%d Dateien\"\n",
	}
	for id := range oneLanguage {
		for _, skeleton := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s skeleton %v", id, skeleton), func(t *testing.T) {
				holds := func(body string, tell func(*model.RawDocument)) []bool {
					var out []bool
					for _, b := range read(t, id, body, tell) {
						out = append(out, b.TargetText("de") != "")
					}
					return out
				}
				german := func(d *model.RawDocument) { d.TargetLocale = "de" }
				elsewhere := func(d *model.RawDocument) { d.TargetLocale, d.TargetElsewhere = "de", true }
				want := []bool{false, false, true}
				assert.Equal(t, want, holds(repeating[id], german))
				assert.Equal(t, []bool{false, false, false}, holds(repeating[id], elsewhere))
				assert.Equal(t, []bool{true}, holds(namedAs(id, "de-DE"), elsewhere), "a template can hold the language it names")

				// Kept as it is where the file is edited, and not written as
				// German where the file is written for German.
				keep := writeIn(t, id, repeating[id], "de", true, func(w format.DataFormatWriter) { w.SetLocale("de") }, func([]*model.Block) {})
				assert.Equal(t, repeating[id], strings.TrimPrefix(keep, `<?xml version="1.0" encoding="UTF-8"?>`))
				written := writeIn(t, id, repeating[id], "de", skeleton, func(w format.DataFormatWriter) { format.WriteInLanguage(w, "de", "") }, func([]*model.Block) {})
				assert.Equal(t, want, holds(written, german), written)
			})
		}
	}
}

// An XLIFF 1.2 file can hold documents in several languages, and name the
// language at the target alone. A proposal's language is its own.
func TestTranslationLanguages_XLIFF(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	reader, err := reg.NewReader("xliff")
	require.NoError(t, err)
	defer reader.Close()
	const body = `<?xml version="1.0" encoding="windows-1252"?><xliff version="1.2">
<file original="a" source-language="en" target-language="de"><body/></file>
<file original="b" source-language="en" target-language="fr"><body/></file>
<file original="c" source-language="en"><body><trans-unit id="1"><source>Save</source><target xml:lang="nl">Opslaan</target>
<alt-trans><target xml:lang="sv">Spara</target></alt-trans></trans-unit></body></file>
</xliff>`
	named, err := format.NamedTranslationLanguages(reader, testutil.RawDocFromString(body, "en"))
	require.NoError(t, err)
	assert.Equal(t, []model.LocaleID{"de", "fr", "nl"}, named)
	named, err = format.NamedTranslationLanguages(reader, testutil.RawDocFromString(strings.Repeat("<", 10), "en"))
	require.NoError(t, err, "a read of the document reports it")
	assert.Empty(t, named)
}

// writeIn reads body as asked and writes it again after edit changed its
// blocks, with the skeleton of body or from its parts alone.
func writeIn(t *testing.T, id registry.FormatID, body string, asked model.LocaleID, skeleton bool, tell func(format.DataFormatWriter), edit func([]*model.Block)) string {
	t.Helper()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	reader, err := reg.NewReader(id)
	require.NoError(t, err)
	defer reader.Close()
	writer, err := reg.NewWriter(id)
	require.NoError(t, err)
	if skeleton {
		store, err := format.NewWiredSkeleton(reader, writer)
		require.NoError(t, err)
		defer store.Close()
	}
	doc := testutil.RawDocFromString(body, "en")
	doc.TargetLocale = asked
	require.NoError(t, format.OpenDocument(t.Context(), reader, doc))
	parts := testutil.CollectParts(t, reader.Read(t.Context()))
	edit(testutil.FilterBlocks(parts))
	if setter, ok := writer.(format.OriginalContentSetter); ok {
		setter.SetOriginalContent([]byte(body))
	}
	tell(writer)
	var out strings.Builder
	require.NoError(t, writer.SetOutputWriter(&out))
	require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	return out.String()
}

// A file kapi writes for a language names that language, however the file it
// is made from does, and holds no translation into another one.
func TestWriteInLanguage(t *testing.T) {
	for id := range oneLanguage {
		for _, tc := range []struct{ had, spelled, names string }{
			{"en", "", "de"},
			{"fr", "", "de"},
			{"fr", "de-DE", "de-DE"},
			{"de-DE", "de-DE", "de-DE"},
		} {
			for _, skeleton := range []bool{true, false} {
				for _, translated := range []bool{true, false} {
					t.Run(fmt.Sprintf("%s from %s spelled %q skeleton %v translated %v", id, tc.had, tc.spelled, skeleton, translated), func(t *testing.T) {
						tell := func(w format.DataFormatWriter) { format.WriteInLanguage(w, "de", model.LocaleID(tc.spelled)) }
						got := writeIn(t, id, namedAs(id, tc.had), "de", skeleton, tell, func(blocks []*model.Block) {
							if translated {
								blocks[0].SetTargetText("de", "Speichern")
							}
						})
						reg := registry.NewFormatRegistry()
						formats.RegisterAll(reg)
						reader, err := reg.NewReader(id)
						require.NoError(t, err)
						named, err := format.NamedTranslationLanguages(reader, testutil.RawDocFromString(got, "en"))
						require.NoError(t, err)
						if id != "po" || tc.names != "de-DE" { // a header spells it de_DE
							assert.Equal(t, []model.LocaleID{model.LocaleID(tc.names)}, named, got)
						}
						switch {
						case translated:
							assert.Contains(t, got, "Speichern")
							assert.NotContains(t, got, "Sichern")
						case tc.had == "de-DE" || tc.had == "en":
							assert.Contains(t, got, "Sichern")
						default:
							assert.NotContains(t, got, "Sichern")
							assert.Equal(t, 1, strings.Count(got, "Save"), "the source does not stand in for the translation: %s", got)
						}
					})
				}
			}
		}
	}
}

// An attribute can have spaces around its equals sign, and another one can end
// in its name.
func TestWriteInLanguage_FindsTheAttribute(t *testing.T) {
	for id, attr := range map[registry.FormatID]string{"xliff": "target-language", "xliff2": "trgLang", "ts": "language"} {
		for _, skeleton := range []bool{true, false} {
			for _, named := range []bool{true, false} {
				if id == "ts" && !named {
					continue // its writer adds no language to a file that names none
				}
				t.Run(fmt.Sprintf("%s skeleton %v named %v", id, skeleton, named), func(t *testing.T) {
					spelled := ` xmlns:x="urn:x" x:other-` + attr + `="fr"`
					if named {
						spelled += "\n " + attr + ` = 'de'`
					}
					for _, tell := range []func(format.DataFormatWriter){
						func(w format.DataFormatWriter) { w.SetLocale("de") },
						func(w format.DataFormatWriter) { format.WriteInLanguage(w, "de", "") },
					} {
						got := writeIn(t, id, fmt.Sprintf(oneLanguage[id], spelled), "de", skeleton, tell, func(blocks []*model.Block) {
							blocks[0].SetTargetText("de", "Speichern")
						})
						blocks := read(t, id, got, func(d *model.RawDocument) { d.TargetLocale = "fr" })
						require.Len(t, blocks, 1, got)
						assert.Equal(t, "Speichern", blocks[0].TargetText("de"), got)
						assert.Len(t, regexp.MustCompile(`\s`+attr+`\s*=`).FindAllString(got, -1), 1, got)
					}
				})
			}
		}
	}
}

// A writer that is only told which translations to write keeps a file that
// holds others as it is.
func TestSetLocaleKeepsTheLanguageOfAFile(t *testing.T) {
	for id := range oneLanguage {
		for _, had := range []string{"fr", "de-DE", "en", ""} {
			t.Run(fmt.Sprintf("%s names %q", id, had), func(t *testing.T) {
				body := namedAs(id, had)
				got := writeIn(t, id, body, "de", true, func(w format.DataFormatWriter) { w.SetLocale("de") }, func([]*model.Block) {})
				assert.Equal(t, strings.TrimSpace(body), strings.TrimSpace(strings.TrimPrefix(got, `<?xml version="1.0" encoding="UTF-8"?>`)))
			})
		}
	}
}

// A file over the limit of a read, or one that stops being readable, can hold
// any language: it is an error, and never a file that names none.
func TestTranslationLanguages_AFileThatCantBeRead(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	const limit = 4096
	for id := range oneLanguage {
		reader, err := reg.NewReader(id)
		require.NoError(t, err)
		defer reader.Close()
		named, ok := reader.(format.TranslationLanguages)
		require.True(t, ok)

		comment := "<!-- a translator -->\n"
		if id == "po" {
			comment = "# a translator\n"
		}
		long := strings.Repeat(comment, 2*limit/len(comment)) + namedAs(id, "de")
		for name, in := range map[string]io.Reader{
			"over the limit": safeio.DefaultBudget().WithMaxBytes(limit).Reader(strings.NewReader(long)),
			"a failing read": io.MultiReader(strings.NewReader(long[:limit]), iotest.ErrReader(errors.New("the disk is gone"))),
		} {
			t.Run(string(id)+" "+name, func(t *testing.T) {
				got, err := named.TranslationLanguages(in)
				require.Error(t, err)
				assert.Empty(t, got)
				if name == "over the limit" {
					assert.ErrorIs(t, err, safeio.ErrByteBudget)
				}
			})
		}
		t.Run(string(id)+" within the limit", func(t *testing.T) {
			got, err := named.TranslationLanguages(safeio.DefaultBudget().Reader(strings.NewReader(long)))
			require.NoError(t, err)
			assert.Equal(t, []model.LocaleID{"de"}, got)
		})
	}
}
