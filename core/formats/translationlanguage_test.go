package formats_test

import (
	"errors"
	"fmt"
	"io"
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
						case tc.had == "de-DE" || (tc.had == "en" && id == "po"):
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
