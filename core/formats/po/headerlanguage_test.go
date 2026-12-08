package po_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
