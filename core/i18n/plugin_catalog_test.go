package i18n_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats/mo"
	"github.com/neokapi/neokapi/core/i18n"
	"github.com/neokapi/neokapi/core/model"
)

// writePluginCatalog writes the compiled catalog of a plugin for one locale.
// Each entry holds the key, the English text and its translation.
func writePluginCatalog(t *testing.T, pluginDir, locale string, entries ...[3]string) {
	t.Helper()
	w := mo.NewWriter()
	var buf bytes.Buffer
	require.NoError(t, w.SetOutputWriter(&buf))
	w.SetLocale(model.LocaleID(locale))
	parts := make(chan *model.Part, len(entries))
	for i, e := range entries {
		b := model.NewBlock("tu"+strconv.Itoa(i+1), e[1])
		b.Name = e[0]
		b.SetTargetText(model.LocaleID(locale), e[2])
		parts <- &model.Part{Type: model.PartBlock, Resource: b}
	}
	close(parts)
	require.NoError(t, w.Write(t.Context(), parts))
	dir := filepath.Join(pluginDir, "i18n")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, locale+".mo"), buf.Bytes(), 0o644))
}

func TestResolve_LoadsPluginCatalogs(t *testing.T) {
	first, second, without := t.TempDir(), t.TempDir(), t.TempDir()
	writePluginCatalog(t, first, "nb", [3]string{"formats.demo.displayName", "Demo file", "Demofil"})
	writePluginCatalog(t, second, "nb", [3]string{"plugins.other.description", "Another plugin", "Et annet tillegg"})

	var warnings []error
	resolve := func(locale string) i18n.Translator {
		return i18n.Resolve(i18n.ResolveOptions{
			Flag:       locale,
			PluginDirs: []string{first, without, second},
			Warn:       func(err error) { warnings = append(warnings, err) },
		})
	}

	for _, locale := range []string{"nb", "nb-NO", "nb_NO"} {
		tr := resolve(locale)
		assert.Equal(t, "Demofil", tr.T("formats.demo.displayName", "Demo file"), locale)
		assert.Equal(t, "Et annet tillegg", tr.T("plugins.other.description", "Another plugin"), locale)
		assert.Equal(t, "Changed since", tr.T("formats.demo.displayName", "Changed since"),
			"a text the catalog was not made for stays in English")
	}
	assert.Equal(t, "Demo file", resolve("fr").T("formats.demo.displayName", "Demo file"))
	assert.Equal(t, "Demo file", resolve("en").T("formats.demo.displayName", "Demo file"))
	assert.Empty(t, warnings, "a plugin without a translation is normal")
}

// A plugin's catalog is asked last, so it adds texts and never replaces one that
// kapi ships.
func TestResolve_APluginNeverReplacesKapisOwnTranslation(t *testing.T) {
	const key, source = "formats.androidxml.displayName", "Android String Resources"
	own := i18n.Resolve(i18n.ResolveOptions{Flag: "nb"}).T(key, source)
	require.NotEqual(t, source, own)

	dir := t.TempDir()
	writePluginCatalog(t, dir, "nb", [3]string{key, source, "Noe helt annet"})
	assert.Equal(t, own, i18n.Resolve(i18n.ResolveOptions{Flag: "nb", PluginDirs: []string{dir}}).T(key, source))
}

func TestResolve_WarnsAboutAPluginCatalogItCannotUse(t *testing.T) {
	for name, content := range map[string]string{
		"empty":            "",
		"source of a .mo":  "msgid \"Demo file\"\nmsgstr \"Demofil\"\n",
		"no gettext magic": "this is a file of more than twenty-eight bytes",
	} {
		t.Run(name, func(t *testing.T) {
			damaged, good := t.TempDir(), t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(damaged, "i18n"), 0o755))
			path := filepath.Join(damaged, "i18n", "nb.mo")
			require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
			writePluginCatalog(t, good, "nb", [3]string{"formats.demo.displayName", "Demo file", "Demofil"})

			var warnings []error
			tr := i18n.Resolve(i18n.ResolveOptions{
				Flag:       "nb",
				PluginDirs: []string{damaged, good},
				Warn:       func(err error) { warnings = append(warnings, err) },
			})
			require.Len(t, warnings, 1)
			require.ErrorContains(t, warnings[0], path)
			assert.Equal(t, "Demofil", tr.T("formats.demo.displayName", "Demo file"), "the other plugin's texts are used")
		})
	}
}
