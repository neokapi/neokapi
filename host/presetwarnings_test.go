package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/pluginhost"
)

// loadedWarnings loads a kapi.yaml with these lines under defaults: and returns
// what a command prints about it.
func loadedWarnings(t *testing.T, a *App, defaults string) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kapi.yaml")
	require.NoError(t, os.WriteFile(path, []byte("version: v1\nname: presets\ndefaults:\n  source_language: en\n"+defaults), 0o600))
	savedHook, savedWarnings, savedPlaces := project.OnKeyWarnings, project.HostWarnings, project.ToolPlaces
	t.Cleanup(func() {
		project.OnKeyWarnings, project.HostWarnings, project.ToolPlaces = savedHook, savedWarnings, savedPlaces
	})
	var got []string
	project.HostWarnings, project.ToolPlaces = a.projectWarnings, a.toolPlaces
	project.OnKeyWarnings = func(_ string, warnings []string) { got = append(got, warnings...) }
	_, err := project.LoadWithOptions(path, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err, "a warning is no error")
	return got
}

func TestPresetWarnings(t *testing.T) {
	a := &App{}
	a.InitRegistries()
	tests := []struct {
		name     string
		defaults string
		want     []string
	}{
		{"a tool that does not exist", `
  tools:
    translat: { batching: single }
`, []string{"defaults.tools.translat is not a known tool. Did you mean translate?"}},
		{"a tool with no similar name", `
  tools:
    summarize: { length: 3 }
`, []string{"defaults.tools.summarize is not a known tool. `kapi tools list` prints the tools."}},
		{"a renamed tool and an alias", `
  tools:
    source-gate: { level: written }
    dnt: { terms: [Kapi] }
`, []string{
			"defaults.tools.dnt is not a known tool. Did you mean dnt-check?",
			"defaults.tools.source-gate is not a known tool. Did you mean translate-after?",
		}},
		{"a setting that the tool does not have", `
  tools:
    translate: { batchng: single, colour: red }
`, []string{
			"defaults.tools.translate.batchng is not a setting of translate. Did you mean batching?",
			"defaults.tools.translate.colour is not a setting of translate. `kapi tools schema translate` prints the settings.",
		}},
		{"a setting of another tool", `
  tools:
    qa: { batching: single }
`, []string{"defaults.tools.qa.batching is not a setting of qa. `kapi tools schema qa` prints the settings."}},
		{"the presets of a language", `
  target_languages: [nb]
  locales:
    nb:
      tools:
        translate: { modell: small }
        pseudo: { prefix: "" }
`, []string{
			"defaults.locales.nb.tools.pseudo is not a known tool. Did you mean pseudo-translate?",
			"defaults.locales.nb.tools.translate.modell is not a setting of translate. Did you mean model?",
		}},
		{"settings that no schema lists", `
  tools:
    translate:
      provider: demo
      credential: work
      batch_size: 4
      term_rules: [{ term: file, replacement: dossier }]
    term-check: { term_rules: [{ term: file, replacement: dossier }] }
    qa: { mode: ai, provider: demo, patterns: [], term_rules: [] }
    redact: { rules: [{ name: id, pattern: "[0-9]+" }], whole_block: true }
    search-replace: { pairs: [] }
    entity-extract: { engine: ner, batch_size: 2, base_url: "" }
    segmentation: { engine: srx, rules: [] }
`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, loadedWarnings(t, a, tt.defaults))
		})
	}
}

// A warning says that a setting does not exist, so kapi has to have the whole
// list of each tool that has a setting.
func TestEveryToolRecordsItsSettings(t *testing.T) {
	a := &App{}
	a.InitRegistries()
	for _, name := range a.ToolReg.Names() {
		s := a.ToolReg.Schema(name)
		require.NotNil(t, s, name)
		if _, complete := s.SettingNames(); !complete {
			assert.Empty(t, s.Properties, "%s: the schema has settings and does not record the ones it leaves out", name)
		}
	}
}

// A tool that an installed plugin declares gets no warning.
func TestPresetWarningsLeaveThePluginToolsAlone(t *testing.T) {
	a := &App{}
	a.InitRegistries()
	const preset = "\n  tools:\n    summarize: { length: 3 }\n"
	require.Len(t, loadedWarnings(t, a, preset), 1)
	a.PluginHost = pluginhost.NewHost([]*pluginhost.Plugin{{Manifest: &manifest.Manifest{
		Plugin:       "summaries",
		Capabilities: manifest.Capabilities{Tools: []manifest.Tool{{Name: "summarize"}}},
	}}}, nil)
	assert.Empty(t, loadedWarnings(t, a, preset))
}

// A tool or a setting that stands beside `tools:` has no effect, and the warning
// has the place where it works.
func TestWarningsForASettingOutsideThePresets(t *testing.T) {
	a := &App{}
	a.InitRegistries()
	for line, want := range map[string]string{
		"batching: single":              "defaults.tools.translate.batching",
		"provider: openai":              "defaults.tools.translate.provider",
		"credential: work":              "defaults.tools.translate.credential",
		"check_double_spaces: true":     "defaults.tools.qa.check_double_spaces",
		"rules: []":                     "defaults.tools.redact.rules or defaults.tools.segmentation.rules",
		"qa: { check_patterns: false }": "defaults.tools.qa",
	} {
		key, _, _ := strings.Cut(line, ":")
		assert.Equal(t, []string{"defaults." + key + " is not a known field. Did you mean " + want + "?"},
			loadedWarnings(t, a, "  "+line+"\n"))
	}
}

// A key that neither kapi nor an installed plugin has gets a warning. It can be a
// key of a plugin that the project lists, so there is none until that plugin is
// installed.
func TestWarningsForAKeyThatNothingUses(t *testing.T) {
	plugin := &pluginhost.Plugin{Manifest: &manifest.Manifest{Plugin: "boards", Version: "1.2.0"}}
	const (
		key   = "  colour: red\n  x-colour: red\n"
		lists = "plugins: { boards: \"^1.0.0\" }\n"
	)
	warning := []string{"defaults.colour has no effect. kapi has no setting with this name here, and no installed plugin uses it."}
	for _, tt := range []struct {
		name      string
		installed []*pluginhost.Plugin
		recipe    string
		want      []string
	}{
		{"no plugin", nil, key, warning},
		{"a listed plugin that is installed", []*pluginhost.Plugin{plugin}, key + lists, warning},
		{"a listed plugin that is not installed", nil, key + lists, nil},
		{"a listed plugin in another version", []*pluginhost.Plugin{plugin}, key + "plugins: { boards: \"^2.0.0\" }\n", nil},
		{"a required plugin that is not installed", nil, key + "requires: { boards: \"^1.0.0\" }\n", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := &App{PluginHost: pluginhost.NewHost(tt.installed, nil)}
			a.InitRegistries()
			assert.Equal(t, tt.want, loadedWarnings(t, a, tt.recipe))
		})
	}
	a := &App{}
	a.InitRegistries()
	assert.Empty(t, loadedWarnings(t, a, key), "the installed plugins are not known")
}

// A setting that a format no longer has gives a warning with its place, and the
// project loads and reads its files.
func TestRemovedSettingWarnings(t *testing.T) {
	a := &App{}
	a.InitRegistries()
	got := loadedWarnings(t, a, `  formats:
    openxml: { config: { excluded_sheets: [Notes], translate_charts: false } }
    json: { config: { excluded_sheets: [Notes] } }
collections:
  - name: books
    path: "in/*.xlsx"
    format: { name: openxml, config: { exclude_colors: [FF0000], translate_sheet_names: true } }
  - name: decks
    content:
      - path: "in/*.pptx"
        format: { name: openxml, config: { include_styles: [Title], included_slides: [1] } }
      - path: "in/*.docx"
        format: { name: nosuch, config: { include_styles: [Title] } }
`)
	const why = " has no effect. The openxml format no longer has this setting."
	assert.Equal(t, []string{
		"defaults.formats.openxml.config.excluded_sheets" + why,
		"collections[books].format.config.exclude_colors" + why,
		"collections[books].format.config.translate_sheet_names" + why,
		"collections[decks].content.format.config.include_styles" + why,
	}, got)
}
