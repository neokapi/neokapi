package html

import (
	"testing"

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

// The reader does not apply element or attribute rules, so a config that sets
// them is refused with the reason rather than accepted and ignored.
func TestApplyMapRefusesElementAndAttributeRules(t *testing.T) {
	for _, key := range []string{"elements", "attributes"} {
		var c Config
		err := c.ApplyMap(map[string]any{key: map[string]any{"img": map[string]any{"rule_types": []any{"INLINE"}}}})
		require.Error(t, err, key)
		assert.Contains(t, err.Error(), key+": the HTML reader does not apply element or attribute rules yet")
		assert.Contains(t, err.Error(), "issues/4915")
	}
}
