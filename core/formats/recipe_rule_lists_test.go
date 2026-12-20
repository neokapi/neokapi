package formats_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/config"
	fschema "github.com/neokapi/neokapi/core/format/schema"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
)

// recipeReaders loads recipe as a kapi.yaml, so each format config holds the
// lists the recipe decoder makes, and applies each content item's config to a
// reader of its format. It returns each reader's config, and the error the
// apply returned, keyed by the item's path.
func recipeReaders(t *testing.T, recipe string) (map[string]any, map[string]error) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "kapi.yaml")
	require.NoError(t, os.WriteFile(path, []byte(recipe), 0o644))
	proj, err := project.Load(path)
	require.NoError(t, err)

	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg, formats.RegisterOptions{SchemaReg: fschema.NewSchemaRegistry(), ConfigReg: config.NewRegistry()})
	configs, errs := map[string]any{}, map[string]error{}
	for _, col := range proj.Collections {
		for _, item := range col.Content {
			r, err := reg.NewReader(registry.FormatID(item.Format.Name))
			require.NoError(t, err, item.Path)
			errs[item.Path] = project.ApplyReaderConfig(r, item.Format.Config)
			configs[item.Path] = r.Config()
		}
	}
	return configs, errs
}

// codeFinderRules reads the CodeFinderRules field of a format's config.
func codeFinderRules(t *testing.T, cfg any) []string {
	t.Helper()
	v := reflect.ValueOf(cfg)
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	f := v.FieldByName("CodeFinderRules")
	require.True(t, f.IsValid(), "%T has CodeFinderRules", cfg)
	return f.Interface().([]string)
}

// Every format that takes code_finder_rules reads them from a recipe, where
// the decoder holds a list as []any.
func TestRecipe_CodeFinderRulesReachEveryFormat(t *testing.T) {
	formatsWithRules := []string{"csv", "html", "json", "markdown", "po", "properties", "tmx", "xliff", "xliff2", "xml", "yaml"}
	var recipe strings.Builder
	recipe.WriteString("version: v1\nname: rules\ndefaults:\n  source_language: en\n  target_languages: [fr]\ncollections:\n  - name: all\n    content:\n")
	for _, name := range formatsWithRules {
		recipe.WriteString("      - path: \"" + name + "/**\"\n        format:\n          name: " + name +
			"\n          config:\n            use_code_finder: true\n            code_finder_rules:\n              - \"\\\\{[a-z]+\\\\}\"\n              - \"%s\"\n")
	}
	configs, errs := recipeReaders(t, recipe.String())
	for _, name := range formatsWithRules {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, errs[name+"/**"], "the format reads its recipe configuration")
			assert.Equal(t, []string{`\{[a-z]+\}`, "%s"}, codeFinderRules(t, configs[name+"/**"]))
		})
	}
}

// The HTML element and attribute rules take lists too.
func TestRecipe_HTMLRuleListsFromARecipe(t *testing.T) {
	configs, errs := recipeReaders(t, `version: v1
name: rules
defaults:
  source_language: en
  target_languages: [fr]
collections:
  - name: pages
    content:
      - path: "**/*.html"
        format:
          name: html
          config:
            elements:
              p:
                rule_types: [TEXTUNIT]
                conditions: [class, EQUALS, lead]
                id_attributes: [id]
                translatable_attributes: [title]
                writable_localizable_attributes: [href]
                read_only_localizable_attributes: [lang]
            attributes:
              alt:
                rule_types: [ATTRIBUTE_TRANS]
                only_these_elements: [img]
                conditions: [role, NOT_EQUALS, presentation]
              title:
                rule_types: [ATTRIBUTE_TRANS]
                all_elements_except: [script]
`)
	require.NoError(t, errs["**/*.html"], "html reads its recipe configuration")
	cfg, ok := configs["**/*.html"].(*html.Config)
	require.True(t, ok, "%T", configs["**/*.html"])
	p := cfg.Elements["p"]
	require.NotNil(t, p)
	assert.Equal(t, []string{"TEXTUNIT"}, p.RuleTypes)
	assert.Equal(t, []string{"class", "EQUALS", "lead"}, p.Conditions)
	assert.Equal(t, []string{"id"}, p.IDAttributes)
	assert.Contains(t, p.TranslatableAttributes, "title")
	assert.Equal(t, []string{"href"}, p.WritableAttributes)
	assert.Equal(t, []string{"lang"}, p.ReadOnlyAttributes)

	alt := cfg.Attributes["alt"]
	require.NotNil(t, alt)
	assert.Equal(t, []string{"ATTRIBUTE_TRANS"}, alt.RuleTypes)
	assert.Equal(t, []string{"img"}, alt.OnlyTheseElements)
	assert.Equal(t, []string{"role", "NOT_EQUALS", "presentation"}, alt.Conditions)
	assert.Equal(t, []string{"script"}, cfg.Attributes["title"].AllElementsExcept)
}
