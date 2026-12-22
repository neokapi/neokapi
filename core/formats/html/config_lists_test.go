package html

import (
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"golang.org/x/net/html"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// A recipe's format config is decoded from YAML, where a list is []any.
func TestApplyMapReadsACodeFinderRuleList(t *testing.T) {
	var values map[string]any
	require.NoError(t, yaml.Unmarshal([]byte("use_code_finder: true\ncode_finder_rules: ['\\{\\w+\\}']\n"), &values))

	var c Config
	require.NoError(t, c.ApplyMap(values))
	assert.Equal(t, []string{`\{\w+\}`}, c.CodeFinderRules)
	assert.Len(t, c.CodeFinderPatterns(), 1)

	err := c.ApplyMap(map[string]any{"code_finder_rules": []any{"ok", 3}})
	require.ErrorContains(t, err, "code_finder_rules[1]")
}

// A recipe's element and attribute rules are read from YAML, where lists are
// []any, and stay on the config by name.
func TestApplyMapReadsElementAndAttributeRules(t *testing.T) {
	var values map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(`
elements:
  DIV:
    rule_types: [exclude]
    conditions: [class, EQUALS, notranslate]
  p:
    id_attributes: [data-key]
    translatable_attributes:
      data-a:
      data-b: [type, NOT_EQUALS, [x, y]]
    writable_localizable_attributes: [href]
    read_only_localizable_attributes: {data-v: [[k, MATCHES, 'v.*'], [k, EQUALS, 3]]}
  "'h[1-6]'": {rule_types: [TEXTUNIT]}
attributes:
  aria-label: {rule_types: [ATTRIBUTE_TRANS], all_elements_except: [span]}
`), &values))

	var c Config
	require.NoError(t, c.ApplyMap(values))
	require.Contains(t, c.Elements, "div", "a plain name is lowercased")
	assert.Equal(t, []format.MarkupRuleType{format.MarkupExclude}, c.Elements["div"].RuleTypes)
	assert.Equal(t, []Condition{{Attribute: "class", Op: format.MarkupEquals, Values: []string{"notranslate"}}}, c.Elements["div"].Conditions)
	p := c.Elements["p"]
	assert.Equal(t, []string{"data-key"}, p.IDAttributes)
	assert.Nil(t, p.TranslatableAttributes["data-a"])
	assert.Equal(t, []string{"x", "y"}, p.TranslatableAttributes["data-b"][0].Values)
	assert.Contains(t, p.WritableAttributes, "href")
	assert.Len(t, p.ReadOnlyAttributes["data-v"], 2)
	assert.Equal(t, []string{"3"}, p.ReadOnlyAttributes["data-v"][1].Values, "a number is compared as written")
	assert.Contains(t, c.Elements, "'h[1-6]'")
	assert.Equal(t, []string{"span"}, c.Attributes["aria-label"].AllElementsExcept)

	// A second map replaces rules by name and keeps the others.
	require.NoError(t, c.ApplyMap(map[string]any{"elements": map[string]any{"p": map[string]any{}}}))
	assert.Empty(t, c.Elements["p"].RuleTypes)
	assert.Contains(t, c.Elements, "div")

	c.Reset()
	assert.Nil(t, c.Elements)
	assert.Nil(t, c.Attributes)
}

// A rule the reader cannot apply is refused with the place it was written.
func TestApplyMapRefusesMalformedRules(t *testing.T) {
	cases := []struct {
		name, yaml, err string
	}{
		{"elements not a map", "elements: [a]", "elements: expected a map"},
		{"rule not a map", "elements: {p: INLINE}", "elements.p: expected a map"},
		{"unknown rule key", "elements: {p: {rule_type: [INLINE]}}", `elements.p: unknown key "rule_type"`},
		{"unknown element rule type", "elements: {p: {rule_types: [ATTRIBUTE_TRANS]}}", `elements.p.rule_types[0]: unknown rule type "ATTRIBUTE_TRANS"`},
		{"unknown attribute rule type", "attributes: {title: {rule_types: [INLINE]}}", `attributes.title.rule_types[0]: unknown rule type "INLINE"`},
		{"rule types not a list", "elements: {p: {rule_types: INLINE}}", "elements.p.rule_types: expected a string list"},
		{"unknown operator", "elements: {p: {conditions: [class, IS, x]}}", "elements.p.conditions: unknown operator IS"},
		{"condition of two items", "elements: {p: {conditions: [class, EQUALS]}}", "expected [attribute, operator, value], got 2 items"},
		{"bad pattern in a condition", "elements: {p: {conditions: [class, MATCHES, '(']}}", "elements.p.conditions: error parsing regexp"},
		{"bad pattern in a name", `elements: {"'('": {rule_types: [INLINE]}}`, "elements.'(': error parsing regexp"},
		{"both element limits", "attributes: {title: {rule_types: [ATTRIBUTE_TRANS], all_elements_except: [a], only_these_elements: [b]}}", "exclude each other"},
		{"attribute list item not a string", "elements: {p: {translatable_attributes: [alt, 3]}}", "elements.p.translatable_attributes[1]: expected a string"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var values map[string]any
			require.NoError(t, yaml.Unmarshal([]byte(tc.yaml), &values))
			var c Config
			err := c.ApplyMap(values)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.err)
		})
	}
}

// The default rules parse, and hold what the reader applied before they were
// data.
func TestDefaultRules(t *testing.T) {
	rs := defaultRules()
	assert.True(t, rs.inline("span"))
	assert.False(t, rs.inline("div"))
	assert.False(t, rs.inline("my-widget"), "an element HTML does not know has no rule")
	assert.True(t, rs.group("table", tokenAttr(nil)))
	assert.True(t, rs.preserveWhitespace("pre", tokenAttr(nil)))

	input := func(typ string) attrFunc { return tokenAttr([]html.Attribute{{Key: "type", Val: typ}}) }
	assert.True(t, rs.translatable("input", "value", input("text")))
	assert.True(t, rs.translatable("input", "value", tokenAttr(nil)), "NOT_EQUALS holds for an absent attribute")
	assert.False(t, rs.translatable("input", "value", input("Password")), "EQUALS and NOT_EQUALS ignore case")
	assert.False(t, rs.translatable("input", "placeholder", input("dummy")))
	assert.True(t, rs.translatable("p", "title", tokenAttr(nil)), "title is translatable on every element")
	assert.False(t, rs.translatable("p", "alt", tokenAttr(nil)))

	translate := func(v string) attrFunc { return tokenAttr([]html.Attribute{{Key: "translate", Val: v}}) }
	for v, want := range map[string][2]bool{"no": {true, true}, "yes": {false, true}, "NO": {false, false}, "": {false, false}} {
		excluded, set := rs.exclusion("p", translate(v))
		assert.Equal(t, want, [2]bool{excluded, set}, "translate=%q", v)
	}
	assert.Equal(t, "x", rs.elementID("p", tokenAttr([]html.Attribute{{Key: "id", Val: "x"}})))
}
