package backend

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats/mo"
	"github.com/neokapi/neokapi/core/model"
)

// The Plugins page shows a plugin's description in the language of the app, also
// when the plugin arrives after the language was set.
func TestListPlugins_ShowsAPluginsOwnTranslations(t *testing.T) {
	root := privateDir(t)
	t.Setenv("KAPI_PLUGINS_DIR", root)
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	real := refreshMediaEngines
	refreshMediaEngines = func() {}
	t.Cleanup(func() { refreshMediaEngines = real })

	app := newTestApp(t)
	app.rescanPlugins()
	require.Equal(t, "nb", app.SetLocale("nb"))

	stageDesktopPlugin(t, root, "demo", "shared")
	dir := filepath.Join(root, "demo")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(
		`{"manifest_version":"1","plugin":"demo","version":"1.0.0","binary":"kapi-demo","description":"Reads demo files"}`), 0o644))
	b := model.NewBlock("tu1", "Reads demo files")
	b.Name = "plugins.demo.description"
	b.SetTargetText("nb", "Leser demofiler")
	parts := make(chan *model.Part, 1)
	parts <- &model.Part{Type: model.PartBlock, Resource: b}
	close(parts)
	w := mo.NewWriter()
	var buf bytes.Buffer
	require.NoError(t, w.SetOutputWriter(&buf))
	w.SetLocale("nb")
	require.NoError(t, w.Write(t.Context(), parts))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "i18n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "i18n", "nb.mo"), buf.Bytes(), 0o644))

	app.pluginsChanged(true)
	plugins := app.ListPlugins()
	require.Len(t, plugins, 1)
	assert.Equal(t, "Leser demofiler", plugins[0].Description)

	app.SetLocale("en")
	assert.Equal(t, "Reads demo files", app.ListPlugins()[0].Description)
}
