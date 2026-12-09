package constraint

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestBlockRuleMatchesKeyGlobs(t *testing.T) {
	r := BlockRule{Keys: []string{"tabs.*", "button.?ave"}}
	for key, want := range map[string]bool{
		"tabs.home":       true,
		"tabs.home.badge": true,
		"tabs":            false,
		"button.save":     true,
		"button.saved":    false,
		"title":           false,
	} {
		assert.Equal(t, want, r.Matches(key), key)
	}
	assert.True(t, BlockRule{Keys: []string{"*"}}.Matches(""))
}

// A selector layers its kind and hard limits over the content item's for the
// blocks it matches, and leaves every other block at the item's.
func TestAtBlockLayersTheMatchingSelector(t *testing.T) {
	point := Constraint{MaxChars: 80, Kind: "label", Allowance: map[string]Percent{"nb": 20},
		Blocks: []BlockRule{{Keys: []string{"tabs.*"}, Constraints: Slot{Kind: "tab", MaxChars: 12}}}}

	tab := point.AtBlock("tabs.home")
	assert.Equal(t, "tab", tab.Kind)
	assert.Equal(t, 12, tab.MaxChars)
	assert.Equal(t, 14, tab.For("nb").MaxChars, "the point's allowance applies to the selector's limit")
	assert.Empty(t, tab.Blocks)

	other := point.AtBlock("title")
	assert.Equal(t, "label", other.Kind)
	assert.Equal(t, 80, other.MaxChars)

	// A selector's kind wins over the format's, as the item's does.
	got := Resolve(point, Constraint{Kind: "heading", MaxChars: 10}, "tabs.home")
	assert.Equal(t, "tab", got.Kind)
	assert.Equal(t, 10, got.MaxChars, "the format's tighter limit still holds")
}

// A block two selectors match is held to both at once.
func TestAtBlockHoldsABlockToEverySelectorThatMatches(t *testing.T) {
	point := Constraint{Blocks: []BlockRule{
		{Keys: []string{"tabs.*"}, Constraints: Slot{Kind: "tab", MaxChars: 12}},
		{Keys: []string{"*.home"}, Constraints: Slot{MaxChars: 10, MaxLines: 1}},
	}}
	got := point.AtBlock("tabs.home")
	assert.Equal(t, 10, got.MaxChars)
	assert.Equal(t, 1, got.MaxLines)
	assert.Equal(t, "tab", got.Kind)
}

// What a selector holds its blocks to is in the point's fingerprint, so a
// changed selector makes what was written under the old one stale.
func TestSelectorsFoldIntoTheFingerprint(t *testing.T) {
	rule := func(n int) Constraint {
		return Constraint{Blocks: []BlockRule{{Keys: []string{"tabs.*"}, Constraints: Slot{MaxChars: n}}}}
	}
	assert.NotEmpty(t, rule(12).For("nb").Fingerprint())
	assert.NotEqual(t, rule(12).For("nb").Fingerprint(), rule(14).For("nb").Fingerprint())
	assert.True(t, rule(12).Measures(), "a selector's hard limit is something to measure")
}

func TestValidateBlocks(t *testing.T) {
	var rules []BlockRule
	require.NoError(t, yaml.Unmarshal([]byte("- keys: [\"tabs.*\"]\n  constraints: {kind: tab, max_chars: 12}\n"), &rules))
	require.NoError(t, ValidateBlocks("blocks", rules))
	err := yaml.Unmarshal([]byte("- keys: [a]\n  constraints: {allowance: {nb: 5%}}\n"), &rules)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "lives in the context store")

	for name, tc := range map[string]struct {
		rules []BlockRule
		want  string
	}{
		"no keys":      {[]BlockRule{{Constraints: Slot{MaxChars: 1}}}, "blocks[0].keys"},
		"empty glob":   {[]BlockRule{{Keys: []string{" "}, Constraints: Slot{MaxChars: 1}}}, "blocks[0].keys[0]"},
		"nothing set":  {[]BlockRule{{Keys: []string{"a"}}}, "blocks[0].constraints"},
		"a bad kind":   {[]BlockRule{{Keys: []string{"a"}, Constraints: Slot{Kind: "Big Button"}}}, "kind"},
	} {
		err = ValidateBlocks("blocks", tc.rules)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.want, name)
	}
}
