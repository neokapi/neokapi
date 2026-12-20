package yaml_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// codeSpanRules is the code-finder configuration of the reference dossiers in
// this repository's recipe: each markdown code span is an inline code.
var codeSpanRules = map[string]any{
	"use_code_finder":   true,
	"code_finder_rules": []any{"(?s)``.+?``|`[^`]+`"},
}

// TestRead_CodeOnlyValueIsNotTranslatable reads values from the reference
// dossiers whose whole text is one code span. A translation of such a value is
// the value itself, so the block is marked non-translatable and no draft is
// owed for it. A value with words beside its code span stays translatable.
func TestRead_CodeOnlyValueIsNotTranslatable(t *testing.T) {
	t.Parallel()
	input := "examples:\n" +
		"  - \"`[\\\"Data\\\", \\\"Lookups\\\"]`\"\n" +
		"  - \"`translated`\"\n" +
		"  - \"`final`\"\n" +
		"  - \"`{ alt: { rule_types: [ATTRIBUTE_TRANS], only_these_elements: [img] } }`\"\n" +
		"  - \"`[\\\"A\\\"]`, `[\\\"C\\\"]`\"\n" +
		"  - \"`[title, para]` extracts the text of `title` and `para` elements\"\n"

	blocks := readBlocks(t, input, codeSpanRules)
	require.Len(t, blocks, 6)
	for _, b := range blocks[:5] {
		assert.False(t, b.Translatable, "%q holds code spans alone", b.SourceText())
	}
	assert.True(t, blocks[5].Translatable)

	// Without the rules each value is text.
	for _, b := range readBlocks(t, input, nil) {
		assert.True(t, b.Translatable)
	}
}
