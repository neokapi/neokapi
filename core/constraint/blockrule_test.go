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
		assert.Equal(t, want, r.Matches(BlockRef{Key: key}), key)
	}
	assert.True(t, BlockRule{Keys: []string{"*"}}.Matches(BlockRef{}))
}

// A selector layers its kind and hard limits over the content item's for the
// blocks it matches, and leaves every other block at the item's.
func TestAtBlockLayersTheMatchingSelector(t *testing.T) {
	point := Constraint{MaxChars: 80, Kind: "label", Allowance: map[string]Percent{"nb": 20},
		Blocks: []BlockRule{{Keys: []string{"tabs.*"}, Constraints: Slot{Kind: "tab", MaxChars: 12}}}}

	tab := point.AtBlock(BlockRef{Key: "tabs.home"})
	assert.Equal(t, "tab", tab.Kind)
	assert.Equal(t, 12, tab.MaxChars)
	assert.Equal(t, 14, tab.For("nb").MaxChars, "the point's allowance applies to the selector's limit")
	assert.Empty(t, tab.Blocks)

	other := point.AtBlock(BlockRef{Key: "title"})
	assert.Equal(t, "label", other.Kind)
	assert.Equal(t, 80, other.MaxChars)

	// A selector's kind wins over the format's, as the item's does.
	got := Resolve(point, Constraint{Kind: "heading", MaxChars: 10}, BlockRef{Key: "tabs.home"})
	assert.Equal(t, "tab", got.Kind)
	assert.Equal(t, 10, got.MaxChars, "the format's tighter limit still holds")
}

// A block two selectors match is held to both at once.
func TestAtBlockHoldsABlockToEverySelectorThatMatches(t *testing.T) {
	point := Constraint{Blocks: []BlockRule{
		{Keys: []string{"tabs.*"}, Constraints: Slot{Kind: "tab", MaxChars: 12}},
		{Keys: []string{"*.home"}, Constraints: Slot{MaxChars: 10, MaxLines: 1}},
	}}
	got := point.AtBlock(BlockRef{Key: "tabs.home"})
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

func TestSlotDecodeAndValidate(t *testing.T) {
	var rules []BlockRule
	require.NoError(t, yaml.Unmarshal([]byte("- keys: [\"tabs.*\"]\n  constraints: {kind: tab, max_chars: 12}\n"), &rules))
	require.NoError(t, rules[0].Constraints.Validate("blocks[0].constraints"))
	err := yaml.Unmarshal([]byte("- keys: [a]\n  constraints: {allowance: {nb: 5%}}\n"), &rules)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "lives in the context store")

	err = Slot{Kind: "Big Button"}.Validate("blocks[0].constraints")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blocks[0].constraints.kind")
	require.Error(t, Slot{MaxChars: -1}.Validate("x"))
	assert.True(t, Slot{}.IsZero())
}

// A selector's signals match the block properties of those names, together
// with its key globs when it names any.
func TestBlockRuleMatchesSignals(t *testing.T) {
	r := BlockRule{Signals: map[string]string{"figma.frame": "Settings/*", "restype": "x-tab"}}
	both := map[string]string{"figma.frame": "Settings/Account", "restype": "x-tab"}
	assert.True(t, r.Matches(BlockRef{Key: "any", Props: both}))
	assert.False(t, r.Matches(BlockRef{Key: "any", Props: map[string]string{"figma.frame": "Settings/Account"}}),
		"every signal must match")
	assert.False(t, r.Matches(BlockRef{Key: "any", Props: map[string]string{"figma.frame": "Home", "restype": "x-tab"}}))

	keyed := BlockRule{Keys: []string{"tabs.*"}, Signals: map[string]string{"restype": "x-tab"}}
	assert.True(t, keyed.Matches(BlockRef{Key: "tabs.home", Props: both}))
	assert.False(t, keyed.Matches(BlockRef{Key: "title", Props: both}), "the key must match too")

	assert.False(t, BlockRule{}.Matches(BlockRef{Key: "x"}), "a rule naming neither keys nor signals matches nothing")
}

// A string seen in several places holds each place on a line of its own, and
// a signal matches it when any line matches. A glob still never spans lines.
func TestBlockRuleMatchesAnyLineOfASignal(t *testing.T) {
	r := BlockRule{Signals: map[string]string{"render.location": "settings/*"}}
	seen := map[string]string{"render.location": "projects/$projectId/main\nsettings/account/main"}
	assert.True(t, r.Matches(BlockRef{Key: "save", Props: seen}), "the second line matches")
	assert.False(t, r.Matches(BlockRef{Key: "save", Props: map[string]string{"render.location": "projects/main\nhome/main"}}))
	assert.False(t, BlockRule{Signals: map[string]string{"render.location": "projects/*settings/*"}}.Matches(BlockRef{Key: "save", Props: seen}),
		"a glob matches within one line")
}

// A selector's signals are in the point's fingerprint, so changing what a
// selector matches by moves the fingerprint.
func TestBlockRuleSignalsFoldIntoTheFingerprint(t *testing.T) {
	at := func(sig string) string {
		return Constraint{Blocks: []BlockRule{{Signals: map[string]string{"restype": sig}, Constraints: Slot{MaxChars: 9}}}}.For("nb").Fingerprint()
	}
	assert.NotEqual(t, at("x-tab"), at("x-button"))
}
