package po_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/po"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// A catalog read with no target language files its translations under the
// language its header declares, so a read of fr.po alone (as `kapi check
// fr.po` makes) holds the French it carries.
func TestReadFilesTranslationsUnderTheHeaderLanguage(t *testing.T) {
	const catalog = "msgid \"\"\nmsgstr \"\"\n\"Language: %s\\n\"\n\nmsgid \"Hello\"\nmsgstr \"%s\"\n"
	read := func(t *testing.T, header, msgstr string, target model.LocaleID) *model.Block {
		t.Helper()
		doc := testutil.RawDocFromString(fmt.Sprintf(catalog, header, msgstr), model.LocaleEnglish)
		doc.TargetLocale = target
		reader := po.NewReader()
		require.NoError(t, reader.Open(t.Context(), doc))
		defer reader.Close()
		blocks := testutil.CollectBlocks(t, reader.Read(t.Context()))
		require.Len(t, blocks, 1)
		return blocks[0]
	}

	t.Run("the header names the language", func(t *testing.T) {
		b := read(t, "pt_BR", "Olá", "")
		assert.Equal(t, []model.LocaleID{"pt-BR"}, b.TargetLocales())
		assert.Equal(t, "Olá", b.TargetText("pt-BR"))
	})
	t.Run("a named target language wins", func(t *testing.T) {
		b := read(t, "pt_BR", "Olá", model.LocaleFrench)
		assert.Equal(t, []model.LocaleID{model.LocaleFrench}, b.TargetLocales())
	})
	t.Run("a header in the source language holds no translation", func(t *testing.T) {
		b := read(t, "en", "Hello", "")
		assert.Empty(t, b.TargetLocales())
	})
	t.Run("a header with no language holds no translation", func(t *testing.T) {
		b := read(t, "", "Bonjour", "")
		assert.Empty(t, b.TargetLocales())
	})
}

// A catalog filled in from one in another language, or from a template, names
// the language it is in, so that the next read finds its translations.
func TestWriteNamesTheLanguageInTheHeader(t *testing.T) {
	const catalog = "msgid \"\"\nmsgstr \"\"\n%s\"Content-Type: text/plain; charset=UTF-8\\n\"\n\nmsgid \"Hello\"\nmsgstr \"%s\"\n"
	for _, tc := range []struct {
		name      string
		locale    model.LocaleID
		had, want string
	}{
		{"from the source catalog", "fr", "\"Language: en\\n\"\n", "\"Language: fr\\n\"\n"},
		{"from a template", "pt-BR", "\"Language: \\n\"\n", "\"Language: pt_BR\\n\"\n"},
		{"the language is there", "pt-BR", "\"Language: pt-br\\n\"\n", "\"Language: pt-br\\n\"\n"},
		{"the language is there with its region", "fr", "\"Language: fr_FR\\n\"\n", "\"Language: fr_FR\\n\"\n"},
		{"from another region", "fr-CA", "\"Language: fr\\n\"\n", "\"Language: fr_CA\\n\"\n"},
		{"no field", "fr", "", ""},
		{"no language to write", "", "\"Language: en\\n\"\n", "\"Language: en\\n\"\n"},
	} {
		msgstr := ""
		if tc.locale != "" {
			msgstr = "Bonjour"
		}
		want := fmt.Sprintf(catalog, tc.want, msgstr)
		write := func(t *testing.T, withSkeleton bool) string {
			t.Helper()
			reader, writer := po.NewReader(), po.NewWriter()
			if withSkeleton {
				store, err := format.NewWiredSkeleton(reader, writer)
				require.NoError(t, err)
				defer store.Close()
			}
			require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(fmt.Sprintf(catalog, tc.had, ""), model.LocaleEnglish)))
			defer reader.Close()
			parts := testutil.CollectParts(t, reader.Read(t.Context()))
			if tc.locale != "" {
				testutil.FilterBlocks(parts)[0].SetTargetText(tc.locale, "Bonjour")
			}
			var out bytes.Buffer
			writer.SetLocale(tc.locale)
			require.NoError(t, writer.SetOutputWriter(&out))
			require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
			require.NoError(t, writer.Close())
			return out.String()
		}
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, want, write(t, true), "into the catalog")
			assert.Contains(t, write(t, false), tc.want, "from its parts")
		})
	}
}
