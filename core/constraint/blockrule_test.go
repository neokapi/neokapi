package constraint

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// A block entry layers its kind and hard limits over the file's for the
// blocks it matches, and leaves every other block at the file's.
func TestAtBlockLayersTheMatchingEntry(t *testing.T) {
	point := Constraint{MaxChars: 80, Kind: "label", Allowance: map[string]Percent{"nb": 20},
		Blocks: []BlockRule{{Keys: []string{"tabs.*"}, Constraints: Slot{Kind: "tab", MaxChars: 12}}}}

	tab := point.AtBlock(BlockRef{Key: "tabs.home"})
	assert.Equal(t, "tab", tab.Kind)
	assert.Equal(t, 12, tab.MaxChars)
	assert.Equal(t, 14, tab.For("nb").MaxChars, "the point's allowance applies to the entry's limit")
	assert.Empty(t, tab.Blocks)

	other := point.AtBlock(BlockRef{Key: "title"})
	assert.Equal(t, "label", other.Kind)
	assert.Equal(t, 80, other.MaxChars)

	// The element's kind, the format's fact, is the narrowest scope and wins
	// over the entry's.
	got := Resolve(point, Constraint{Kind: "heading", MaxChars: 10}, BlockRef{Key: "tabs.home"})
	assert.Equal(t, "heading", got.Kind)
	assert.Equal(t, 10, got.MaxChars, "the format's tighter limit still holds")
	got = Resolve(point, Constraint{MaxChars: 40}, BlockRef{Key: "tabs.home"})
	assert.Equal(t, "tab", got.Kind, "with no kind on the element, the entry's applies")
	assert.Equal(t, 12, got.MaxChars, "an element's looser limit does not widen the entry's")
}

// A narrower scope replaces the kind, the note and translate, and can only
// tighten a limit.
func TestSlotOverKeepsTheStrictestLimit(t *testing.T) {
	no := false
	file := Slot{Kind: "body", MaxChars: 40, Note: "Card copy."}.Over(Constraint{MaxChars: 60, MaxLines: 2})
	assert.Equal(t, 40, file.MaxChars)
	assert.Equal(t, 2, file.MaxLines)
	entry := Slot{Kind: "label", MaxChars: 80, Translate: &no}.Over(file)
	assert.Equal(t, "label", entry.Kind)
	assert.Equal(t, 40, entry.MaxChars, "a wider limit at a narrower scope does not loosen the file's")
	assert.Equal(t, "Card copy.", entry.Note, "the note carries down")
	assert.False(t, entry.Translates())
	assert.True(t, file.Translates())

	l := entry.For("nb")
	assert.True(t, l.Untranslated)
	assert.Equal(t, "Card copy.", l.Note)
	assert.NotEqual(t, l.Fingerprint(), file.For("nb").Fingerprint(), "the note and translate are in the fingerprint")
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

func TestSlotValidate(t *testing.T) {
	require.NoError(t, Slot{Kind: "tab", MaxChars: 12}.Validate("blocks[0]"))
	err := Slot{Kind: "Big Button"}.Validate("blocks[0]")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blocks[0].kind")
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

// A signal's glob matches the property's whole value.
func TestBlockRuleMatchesTheWholeSignalValue(t *testing.T) {
	r := BlockRule{Signals: map[string]string{"androidxml.product": "tablet"}}
	assert.True(t, r.Matches(BlockRef{Key: "save", Props: map[string]string{"androidxml.product": "tablet"}}))
	assert.False(t, r.Matches(BlockRef{Key: "save", Props: map[string]string{"androidxml.product": "default\ntablet"}}),
		"a value is one value, never a list of lines")
}

// A selector's signals are in the point's fingerprint, so changing what a
// selector matches by moves the fingerprint.
func TestBlockRuleSignalsFoldIntoTheFingerprint(t *testing.T) {
	at := func(sig string) string {
		return Constraint{Blocks: []BlockRule{{Signals: map[string]string{"restype": sig}, Constraints: Slot{MaxChars: 9}}}}.For("nb").Fingerprint()
	}
	assert.NotEqual(t, at("x-tab"), at("x-button"))
}
