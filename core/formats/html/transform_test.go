package html

import (
	"testing"

	"github.com/neokapi/neokapi/core/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOkapiHTMLTransform_Registration(t *testing.T) {
	assert.True(t, config.DefaultTransforms.Has(
		config.OkapiFilterConfigKind("html"), config.FormatConfigKind("html")))
}

func TestOkapiHTMLTransform_DropsOkapiOnlyParams(t *testing.T) {
	from := config.OkapiFilterConfigKind("html")
	to := config.FormatConfigKind("html")
	spec := map[string]any{
		"quoteMode":        3,
		"quoteModeDefined": true,
		"parser": map[string]any{
			"preserveWhitespace": true,
			"assumeWellformed":   true,
		},
		"elements": map[string]any{
			"pre": map[string]any{"ruleTypes": []string{"EXCLUDE"}},
		},
		"useCodeFinder":   true,
		"codeFinderRules": []string{`<\/?[a-z]+>`},
	}

	result, err := config.DefaultTransforms.Transform(from, to, spec)
	require.NoError(t, err)

	// Okapi-only top-level params dropped
	assert.Nil(t, result["quote_mode"])
	assert.Nil(t, result["quote_mode_defined"])

	// Parser: assumeWellformed dropped, preserveWhitespace kept
	parser, ok := result["parser"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, parser["preserve_whitespace"])
	assert.Nil(t, parser["assume_wellformed"])

	// Element rules kept, their keys in snake_case, and the transformed
	// config applies.
	assert.Equal(t, map[string]any{"pre": map[string]any{"rule_types": []string{"EXCLUDE"}}}, result["elements"])
	var cfg Config
	require.NoError(t, cfg.ApplyMap(result))
	assert.Contains(t, cfg.Elements, "pre")

	// Shared params kept
	assert.Equal(t, true, result["use_code_finder"])
	assert.NotNil(t, result["code_finder_rules"])
}

func TestOkapiHTMLTransform_EmptySpec(t *testing.T) {
	result, err := config.DefaultTransforms.Transform(
		config.OkapiFilterConfigKind("html"), config.FormatConfigKind("html"), map[string]any{})
	require.NoError(t, err)
	assert.Empty(t, result)
}

func TestOkapiHTMLTransform_ParserAllOkapiOnly(t *testing.T) {
	spec := map[string]any{
		"parser": map[string]any{
			"assumeWellformed": true,
		},
	}
	result, err := config.DefaultTransforms.Transform(
		config.OkapiFilterConfigKind("html"), config.FormatConfigKind("html"), spec)
	require.NoError(t, err)
	assert.Nil(t, result["parser"])
}

func TestOkapiHTMLTransform_NonMapParser(t *testing.T) {
	spec := map[string]any{
		"parser": "invalid",
	}
	result, err := config.DefaultTransforms.Transform(
		config.OkapiFilterConfigKind("html"), config.FormatConfigKind("html"), spec)
	require.NoError(t, err)
	assert.Equal(t, "invalid", result["parser"])
}

// An Okapi rule set in the shape of okf_html's own configuration maps through
// and applies: its camelCase keys become snake_case, and elementType goes.
func TestOkapiHTMLTransform_MapsElementAndAttributeRules(t *testing.T) {
	spec := map[string]any{
		"elements": map[string]any{
			"meta": map[string]any{
				"ruleTypes": []any{"ATTRIBUTES_ONLY"},
				"translatableAttributes": map[string]any{"content": []any{
					[]any{"http-equiv", "EQUALS", "keywords"},
					[]any{"name", "EQUALS", []any{"keywords", "description"}},
				}},
				"writableLocalizableAttributes": map[string]any{"content": []any{"http-equiv", "EQUALS", []any{"content-language"}}, "charset": nil},
				"readOnlyLocalizableAttributes": map[string]any{"content": []any{"name", "EQUALS", []any{"generator"}}},
			},
			"a": map[string]any{
				"ruleTypes":              []any{"INLINE"},
				"elementType":            "link",
				"translatableAttributes": []any{"title", "accesskey"},
				"idAttributes":           []any{"id"},
			},
		},
		"attributes": map[string]any{
			"dir":   map[string]any{"ruleTypes": []any{"ATTRIBUTE_WRITABLE"}, "allElementsExcept": []any{"html"}},
			"title": map[string]any{"ruleTypes": []any{"ATTRIBUTE_TRANS"}, "onlyTheseElements": []any{"abbr"}},
		},
	}
	result, err := config.DefaultTransforms.Transform(
		config.OkapiFilterConfigKind("html"), config.FormatConfigKind("html"), spec)
	require.NoError(t, err)

	a := result["elements"].(map[string]any)["a"].(map[string]any)
	assert.NotContains(t, a, "element_type")
	assert.Contains(t, a, "translatable_attributes")
	assert.Contains(t, a, "id_attributes")

	var cfg Config
	require.NoError(t, cfg.ApplyMap(result))
	assert.Contains(t, cfg.Elements["meta"].ReadOnlyAttributes, "content")
	assert.Contains(t, cfg.Elements["meta"].WritableAttributes, "charset")
	assert.Equal(t, []string{"html"}, cfg.Attributes["dir"].AllElementsExcept)
	assert.Equal(t, []string{"abbr"}, cfg.Attributes["title"].OnlyTheseElements)
}
