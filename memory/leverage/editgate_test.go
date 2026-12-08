package leverage_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/edit"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/leverage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The gate, end to end through the real matcher and the real provider.
//
// The classifier is unit-tested next to itself; what this proves is that the
// verdict survives the round trip. A block that gained a full stop is answered
// as a cosmetic edit though it scores 91, and a block whose meaning was
// inverted gets no answer at all though it scores 94: the provider asks the
// corpus for exact matches and cosmetic edits only.
//
// Those two numbers are the whole argument. Ranked by score the inversion looks
// like the better match, so any single fill floor between them fills the
// dangerous one and refuses the harmless one.

const (
	longSource = "You must accept the terms before we can activate your account"
	longTarget = "Du må godta vilkårene før vi kan aktivere kontoen din"
)

func providerWith(t *testing.T, source, target string) *leverage.Provider {
	t.Helper()
	return leverage.NewProvider(storeWith(t, source, target))
}

func storeWith(t *testing.T, source, target string) *memory.InMemoryStore {
	t.Helper()
	tm := memory.NewInMemoryStore()
	require.NoError(t, tm.Add(t.Context(), memory.Entry{
		ID:          "approved",
		HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: source}}},
			"nb": {{Text: &model.TextRun{Text: target}}},
		},
	}))
	return tm
}

func blockOf(text string) *model.Block {
	b := &model.Block{ID: "b", Translatable: true}
	b.SetSourceText(text)
	return b
}

func TestLookupBlockClassifiesTheEdit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		source  string
		current string
		want    edit.Kind
	}{
		{"unchanged", longSource, longSource, edit.None},
		{
			// Scores 94, and the same edit on the /coordinate ladder's
			// sentence scores 95. Ranked by percentage these are the best
			// non-exact matches there are, and they say the opposite thing.
			name:    "a negation added",
			source:  longSource,
			current: "You must not accept the terms before we can activate your account",
			want:    edit.Substantive,
		},
		{
			// Scores 91 — lower than the negation, and completely harmless.
			name:    "a full stop on a short label",
			source:  "Get started",
			current: "Get started.",
			want:    edit.Cosmetic,
		},
		{
			name:    "a number changed",
			source:  "Cancel within 30 days",
			current: "Cancel within 3 days",
			want:    edit.Substantive,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := providerWith(t, tt.source, longTarget)
			m, ok := p.Lookup(t.Context(), corememory.Request{Block: blockOf(tt.current), Source: "en", Target: "nb"})
			if !tt.want.SafeToFill() {
				assert.False(t, ok, "a substantive edit has no answer to fill from")
				return
			}
			require.True(t, ok, "the corpus holds an answer for these words")
			assert.Equal(t, tt.want, m.Edit)
		})
	}
}

// TestTheDangerousMatchOutscoresTheHarmlessOne pins the inversion the
// classifier exists to correct. If this ever stops holding, the argument for
// classifying rather than scoring has changed and should be re-made.
func TestTheDangerousMatchOutscoresTheHarmlessOne(t *testing.T) {
	t.Parallel()

	// The scores are what a similarity search a person starts would show.
	search := memory.LookupOptions{MinScore: 0.01, MaxResults: 1}
	negationText := "You must not accept the terms before we can activate your account"
	negation := storeWith(t, longSource, longTarget)
	nm, err := negation.Lookup(t.Context(), blockOf(negationText), "en", "nb", search)
	require.NoError(t, err)
	require.Len(t, nm, 1)

	fullStop := storeWith(t, "Get started", "Kom i gang")
	fm, err := fullStop.Lookup(t.Context(), blockOf("Get started."), "en", "nb", search)
	require.NoError(t, err)
	require.Len(t, fm, 1)

	assert.Greater(t, nm[0].Score, fm[0].Score,
		"the percentage ranks the meaning inversion above the full stop")

	_, ok := leverage.NewProvider(negation).Lookup(t.Context(), corememory.Request{Block: blockOf(negationText), Source: "en", Target: "nb"})
	assert.False(t, ok, "and an automatic fill gets no answer for the inversion")
	m, ok := leverage.NewProvider(fullStop).Lookup(t.Context(), corememory.Request{Block: blockOf("Get started."), Source: "en", Target: "nb"})
	require.True(t, ok)
	assert.Equal(t, edit.Cosmetic, m.Edit, "and the full stop as a cosmetic edit")
}
