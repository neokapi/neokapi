package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/cli/pluginattach"
	"github.com/neokapi/neokapi/core/formats/mo"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/host/output"
)

const demoPluginManifest = `{
  "manifest_version": "1",
  "plugin": "demo",
  "version": "1.0.0",
  "binary": "kapi-demo",
  "capabilities": {
    "commands": [{"name": "greet", "short": "Greet a person", "flags": []}],
    "command_contributions": [{
      "command": "init",
      "handler": "init-greet",
      "engage_when": "greet",
      "flags": [{"name": "greet", "type": "bool", "description": "Greet the new project"}]
    }],
    "formats": [{"name": "demo", "display_name": "Demo file", "extensions": [".demo"], "capabilities": ["read"]}]
  },
  "daemon": {"idle_timeout_seconds": 5, "handshake": {"type": "stdio-handshake", "fields": ["socket", "version"]}}
}`

// installDemoPlugin puts a plugin with Norwegian texts into a plugin directory
// of its own, and returns an App that has discovered it.
func installDemoPlugin(t *testing.T) (a *App, catalog string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0o700))
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KAPI_PLUGINS_DIR", root)
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	t.Setenv("KAPI_LANG", "nb")

	dir := filepath.Join(root, "demo")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "i18n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(demoPluginManifest), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "kapi-demo"), []byte("#!/bin/sh\n"), 0o755))

	entries := [][3]string{
		{"formats.demo.displayName", "Demo file", "Demofil"},
		{"cli.commands.kapi.greet.short", "Greet a person", "Hils på en person"},
		{"cli.commands.kapi.init.flags.greet.usage", "Greet the new project", "Hils på det nye prosjektet"},
	}
	w := mo.NewWriter()
	var buf bytes.Buffer
	require.NoError(t, w.SetOutputWriter(&buf))
	w.SetLocale("nb")
	parts := make(chan *model.Part, len(entries))
	for i, e := range entries {
		b := model.NewBlock("tu"+strconv.Itoa(i+1), e[1])
		b.Name = e[0]
		b.SetTargetText("nb", e[2])
		parts <- &model.Part{Type: model.PartBlock, Resource: b}
	}
	close(parts)
	require.NoError(t, w.Write(t.Context(), parts))
	catalog = filepath.Join(dir, "i18n", "nb.mo")
	require.NoError(t, os.WriteFile(catalog, buf.Bytes(), 0o644))

	a = &App{}
	a.InitRegistries()
	a.InitPluginHost()
	t.Cleanup(a.Shutdown)
	// App.Init sets the language of the output for the whole process.
	t.Cleanup(func() { output.SetTranslator(nil) })
	require.NotNil(t, a.PluginHost.Plugin("demo"), "the plugin is discovered")
	return a, catalog
}

func TestFormatsList_ShowsNamesInTheLanguageOfTheInterface(t *testing.T) {
	a, _ := installDemoPlugin(t)
	require.NoError(t, a.Init())

	cmd := NewFormatsCmd(a)
	cmd.PersistentFlags().Bool("json", false, "")
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"list", "--json"})
	require.NoError(t, cmd.Execute())

	assert.Contains(t, out.String(), `"Demofil"`, "the plugin's format, from the plugin's catalog")
	own := a.T().T("formats.androidxml.displayName", "Android String Resources")
	require.NotEqual(t, "Android String Resources", own)
	assert.Contains(t, out.String(), `"`+own+`"`, "a built-in format, from kapi's catalog")
	assert.NotContains(t, out.String(), `"Android String Resources"`)
}

func TestCommandHelp_TranslatesAPluginsCommands(t *testing.T) {
	a, catalog := installDemoPlugin(t)
	// help returns the texts kapi shows for the plugin's command and for the flag
	// the plugin adds to a command of kapi.
	help := func() (command, flag string) {
		root := &cobra.Command{Use: "kapi"}
		root.AddCommand(&cobra.Command{Use: "init", RunE: func(*cobra.Command, []string) error { return nil }})
		warn := func(msg string) { t.Error(msg) }
		pluginattach.AttachCommands(root, a.PluginHost, warn)
		pluginattach.AttachContributions(root, a.PluginHost, warn)
		LocalizeCommandHelp(root, HelpTranslator(a))
		greet, _, err := root.Find([]string{"greet"})
		require.NoError(t, err)
		init, _, err := root.Find([]string{"init"})
		require.NoError(t, err)
		require.NotNil(t, init.Flags().Lookup("greet"))
		return greet.Short, init.Flags().Lookup("greet").Usage
	}

	command, flag := help()
	assert.Equal(t, "Hils på en person", command)
	assert.Equal(t, "Hils på det nye prosjektet", flag)

	require.NoError(t, os.Remove(catalog))
	command, flag = help()
	assert.Equal(t, "Greet a person", command, "a plugin without translations keeps its English texts")
	assert.Equal(t, "Greet the new project", flag)
}
