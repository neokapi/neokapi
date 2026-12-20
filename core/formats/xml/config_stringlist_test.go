package xml

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A list key takes the shape YAML and JSON decode to, the shape Go callers
// set, and no value at all.
func TestApplyMapStringLists(t *testing.T) {
	var c Config
	require.NoError(t, c.ApplyMap(map[string]any{
		"translatable_elements":   []any{"p", "li"},
		"translatable_attributes": []string{"alt"},
		"inline_elements":         nil,
	}))
	assert.Equal(t, []string{"p", "li"}, c.TranslatableElements)
	assert.Equal(t, []string{"alt"}, c.TranslatableAttributes)
	assert.Empty(t, c.InlineElements)

	err := c.ApplyMap(map[string]any{"translatable_elements": []any{"p", 1}})
	require.EqualError(t, err, "translatable_elements[1]: expected a string, got int")
}
