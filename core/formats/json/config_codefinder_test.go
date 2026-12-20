package json

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A recipe's code_finder_rules list decodes from YAML as []any.
func TestApplyMapCodeFinderRulesFromAList(t *testing.T) {
	var c Config
	require.NoError(t, c.ApplyMap(map[string]any{"code_finder_rules": []any{`\{\w+\}`}}))
	assert.Equal(t, []string{`\{\w+\}`}, c.CodeFinderRules)
}
