package project

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/project/projecttest"
)

func loadWarningRecipe(t *testing.T, body string) *KapiProject {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kapi.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	p, err := Load(path)
	require.NoError(t, err, "the recipe must load; the point is that it loads and is wrong")
	return p
}

// TestKeyWarningsCatchTheRecipeThatCostASweep.
//
// This is the recipe verbatim, near-miss keys and all. It loads, validates, and
// reports one collection with no content — the only thing the validator asks
// about explicitly. Everything else about it is wrong and was silent. See #2223.
func TestKeyWarningsCatchTheRecipeThatCostASweep(t *testing.T) {
	p := loadWarningRecipe(t, `version: v1
name: northwind
defaults:
  source: en
  targets: [nb]
collections:
  - name: app
    content:
      - path: src/locales/en.json
`)
	warnings := p.KeyWarnings()
	assert.Contains(t, warnings, "defaults.source is not a known field. Did you mean source_language?")
	assert.Contains(t, warnings, "defaults.targets is not a known field. Did you mean target_languages?")
}

// TestKeyWarningsLeaveExtensionsAlone.
//
// Extras exists so a platform layer can carry its own keys through a
// framework-only round trip. A warning that fired on those would train its
// reader to ignore it, and the mechanism would be worse than no mechanism.
func TestKeyWarningsLeaveExtensionsAlone(t *testing.T) {
	p := loadWarningRecipe(t, `version: v1
name: northwind
defaults:
  source_language: en
  telemetry_endpoint: https://example.invalid
collections:
  - name: app
    review_board: platform-team
    content:
      - path: a.json
`)
	assert.Empty(t, p.KeyWarnings(), "a key that resembles nothing is an extension, not a typo")
	assert.Equal(t, []string{"collections[app].review_board", "defaults.telemetry_endpoint"}, p.UnusedKeys())
}

// TestUnusedKeysLeaveOutWhatHasAUse: a key of an extension, at each place it can
// be, and a key that a person keeps for notes of their own. A key of an extension
// in another place gets a warning with the right one.
func TestUnusedKeysLeaveOutWhatHasAUse(t *testing.T) {
	projecttest.ResetExtensions()
	t.Cleanup(projecttest.ResetExtensions)
	RegisterExtension(Extension{Name: "boards", Scope: ScopeProject, Group: "boards"})
	RegisterExtension(Extension{Name: "board_size", Scope: ScopeItem, Group: "boards"})
	p := loadWarningRecipe(t, `version: v1
name: northwind
boards: { url: https://example.invalid }
x-owner: docs team
x-flow: the old one
colour: red
defaults:
  source_language: en
  boards: main
  x-note: kept for later
collections:
  - path: a.json
    board_size: 3
  - name: app
    board_size: 3
    content:
      - path: b.json
        board_size: 3
        x-why: the old folder
        colour: red
      - path: c.json
        colour: red
`)
	assert.Equal(t, []string{"collections[app].board_size", "collections[app].content.colour", "colour"}, p.UnusedKeys())
	assert.Equal(t, []string{
		"defaults.boards is not a known field. Did you mean boards at the top level of kapi.yaml?",
	}, p.KeyWarnings())
}

// TestKeyWarningsFindATypo: a wrong letter in a field that exists.
//
// The recipe still has to load. A typo that leaves a collection with no content
// is caught by the validator with a real error, which is the outcome that never
// needed a warning; these are the ones that load and quietly do the wrong thing.
func TestKeyWarningsFindATypo(t *testing.T) {
	p := loadWarningRecipe(t, `version: v1
name: northwind
defaults:
  sourcelanguage: en
collections:
  - name: app
    bse: src/locales
    content:
      - path: a.json
`)
	warnings := p.KeyWarnings()
	require.NotEmpty(t, warnings)
	assert.Contains(t, warnings, "collections[app].bse is not a known field. Did you mean base?")
	assert.Contains(t, warnings, "defaults.sourcelanguage is not a known field. Did you mean source_language?")
}

// TestKeyWarningsAreStable: the dataset a caller prints must not reorder
// between runs, and Extras is a map.
func TestKeyWarningsAreStable(t *testing.T) {
	body := `version: v1
name: northwind
defaults:
  source: en
  targets: [nb]
  materialise: manual
collections:
  - name: app
    content:
      - path: a.json
`
	first := loadWarningRecipe(t, body).KeyWarnings()
	for range 8 {
		assert.Equal(t, first, loadWarningRecipe(t, body).KeyWarnings())
	}
}

// TestKnownFieldsComeFromTheStruct: the list is reflected, not written down, so
// a field added to Defaults is known here without anyone remembering to add it.
func TestKnownFieldsComeFromTheStruct(t *testing.T) {
	fields := knownFields(reflect.TypeFor[Defaults]())
	assert.Contains(t, fields, "source_language")
	assert.Contains(t, fields, "target_languages")
	assert.Contains(t, fields, "materialize")
	assert.NotContains(t, fields, "", "an inline or skipped field contributes no key")
}

// TestClosestKey: of two fields within the distance, the nearer one is
// suggested, whatever their order.
func TestClosestKey(t *testing.T) {
	for _, tt := range []struct {
		key   string
		known []string
		want  string
	}{
		{"gate", []string{"name", "gates"}, "gates"},
		{"gate", []string{"gates", "name"}, "gates"},
		{"source", []string{"sources", "source_language"}, "source_language"},
		{"batchng", []string{"batching", "batch_size"}, "batching"},
		{"colour", []string{"name", "gates"}, ""},
		{"gates", []string{"name", "gates"}, ""},
	} {
		got, ok := ClosestKey(tt.key, tt.known)
		assert.Equal(t, tt.want, got, "%s in %v", tt.key, tt.known)
		assert.Equal(t, tt.want != "", ok)
	}
}

// TestKeyWarningsForAGateUnderDefaults: a project with `gate` under defaults:
// loads and has no gate, so the warning gives the place where gates apply. A
// key that an extension registered gets no such warning.
func TestKeyWarningsForAGateUnderDefaults(t *testing.T) {
	projecttest.ResetExtensions()
	t.Cleanup(projecttest.ResetExtensions)
	RegisterExtension(Extension{Name: "gated", Scope: ScopeDefaults, Group: "boards"})
	p := loadWarningRecipe(t, `version: v1
name: northwind
defaults:
  source_language: en
  gate: ship
  shipgate: { established: 100 }
  sources: en
  gated: main
  telemetry_endpoint: https://example.invalid
collections:
  - name: app
    path: a.json
`)
	assert.Equal(t, []string{
		"defaults.gate is not a known field. Did you mean gates at the top level of kapi.yaml?",
		"defaults.shipgate is not a known field. Did you mean ship_gate at the top level of kapi.yaml?",
		"defaults.sources is not a known field. Did you mean source_language?",
	}, p.KeyWarnings())
}

// TestKeyWarningsForAKeyInTheWrongPlace: a field of another place, a tool and a
// setting of a tool load as unknown keys and have no effect. The warning has the
// place where each one belongs.
func TestKeyWarningsForAKeyInTheWrongPlace(t *testing.T) {
	saved := ToolPlaces
	t.Cleanup(func() { ToolPlaces = saved })
	ToolPlaces = func(key string) (string, []string) {
		switch key {
		case "translate", "segmentation":
			return key, nil
		case "batching", "context", "source_locale", "target_locale":
			return "", []string{"translate." + key}
		case "rules":
			return "", []string{"redact.rules", "segmentation.rules"}
		}
		return "", nil
	}
	at := map[string]string{
		"top": `%s
defaults: { source_language: en }
collections: [{ name: app, content: [{ path: a.json }] }]
`,
		"defaults": `defaults:
  source_language: en
  %s
collections: [{ name: app, content: [{ path: a.json }] }]
`,
		"collection": `defaults: { source_language: en }
collections:
  - name: app
    %s
    content: [{ path: a.json }]
`,
		"content": `defaults: { source_language: en }
collections:
  - name: app
    content:
      - path: a.json
        %s
      - path: b.json
        %[1]s
`,
	}
	for _, tt := range []struct{ place, line, want string }{
		// A field of another place.
		{"top", "target_languages: [nb]", "target_languages is not a known field. Did you mean defaults.target_languages?"},
		{"top", "source_only: true", "source_only is not a known field. Did you mean collections[].source_only?"},
		{"top", "flow: ship", "flow is not a known field. Did you mean defaults.flow?"},
		{"defaults", "flows: {}", "defaults.flows is not a known field. Did you mean flows at the top level of kapi.yaml?"},
		{"defaults", "blocks: []", "defaults.blocks is not a known field. Did you mean collections[].content[].blocks?"},
		{"collection", "encoding: utf-8", "collections[app].encoding is not a known field. Did you mean defaults.encoding?"},
		{"content", "source_only: true", "collections[app].content.source_only is not a known field. Did you mean collections[].source_only?"},
		// A language key by another name, here and elsewhere.
		{"defaults", "target_langs: [nb]", "defaults.target_langs is not a known field. Did you mean target_languages?"},
		{"defaults", "target_locale: nb", "defaults.target_locale is not a known field. Did you mean target_languages?"},
		{"top", "source_locale: en", "source_locale is not a known field. Did you mean defaults.source_language?"},
		// A tool, and a setting of a tool.
		{"defaults", "translate: { batching: single }", "defaults.translate is not a known field. Did you mean defaults.tools.translate?"},
		{"top", "batching: single", "batching is not a known field. Did you mean defaults.tools.translate.batching?"},
		{"collection", "context: none", "collections[app].context is not a known field. Did you mean defaults.tools.translate.context?"},
		{"defaults", "rules: []", "defaults.rules is not a known field. Did you mean defaults.tools.redact.rules or defaults.tools.segmentation.rules?"},
		// A field with the name of a tool, and one that starts a field of the same place.
		{"top", "segmentation: {}", "segmentation is not a known field. Did you mean defaults.segmentation?"},
		{"defaults", "target: nb", "defaults.target is not a known field. Did you mean target_languages?"},
		// The id of a project has no meaning on a collection.
		{"collection", "id: app", ""},
	} {
		t.Run(tt.place+" "+tt.line, func(t *testing.T) {
			var want []string
			if tt.want != "" {
				want = []string{tt.want}
			}
			got := loadWarningRecipe(t, "version: v1\nname: northwind\n"+fmt.Sprintf(at[tt.place], tt.line)).KeyWarnings()
			assert.ElementsMatch(t, want, got)
		})
	}
}

// TestKeyWarningsLeaveARegisteredKeyAlone: a key that an extension registered has
// an effect, though a tool has a setting with this name.
func TestKeyWarningsLeaveARegisteredKeyAlone(t *testing.T) {
	saved := ToolPlaces
	t.Cleanup(func() { ToolPlaces = saved })
	ToolPlaces = func(string) (string, []string) { return "", []string{"redact.rules"} }
	projecttest.ResetExtensions()
	t.Cleanup(projecttest.ResetExtensions)
	for _, scope := range []Scope{ScopeProject, ScopeDefaults, ScopeCollection} {
		RegisterExtension(Extension{Name: "rules", Scope: scope, Group: "boards"})
	}
	p := loadWarningRecipe(t, `version: v1
name: northwind
rules: []
defaults: { source_language: en, rules: [] }
collections: [{ name: app, rules: [], content: [{ path: a.json }] }]
`)
	assert.Empty(t, p.KeyWarnings())
}
