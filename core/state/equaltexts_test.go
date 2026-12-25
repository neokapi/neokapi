package state_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// One change anywhere in a document of repeated texts turns no verdict into another
// one, and no words have a verdict more often than before, also where only some of
// the equal texts were decided. The checkout noted them when it filed its records.
func TestFollow_RandomChanges(t *testing.T) {
	ctx := t.Context()
	w := newSharedProject(t).checkout("here")
	words := []string{"Yes", "No", "On"}
	kept, dropped := 0, 0
	for seed := range uint64(1500) {
		rnd := rand.New(rand.NewPCG(seed, 11))
		word := func() string {
			if rnd.IntN(4) == 0 {
				return fmt.Sprintf("Text %d", rnd.IntN(1000))
			}
			return words[rnd.IntN(len(words))]
		}
		blocksOf := func(says []string, untranslated int) []*model.Block {
			var out []*model.Block
			for i, text := range says {
				if i == untranslated {
					out = append(out, model.NewBlock("tu", text))
					continue
				}
				out = append(out, texts(text, "Le "+text))
			}
			return out
		}
		scope, variant := fmt.Sprintf("d-%d", seed), model.Variant("nb")
		var says, verdicts []string
		var from []int
		for i := range 2 + rnd.IntN(9) {
			says, from = append(says, word()), append(from, i)
			verdicts = append(verdicts, []string{"approved", "rejected", "", "approved"}[rnd.IntN(4)])
		}
		before, doc := slices.Clone(says), document(blocksOf(says, -1)...)
		var records []state.UnitState
		for i, verdict := range verdicts {
			if verdict != "" {
				records = append(records, decided(doc, i, verdict))
			}
		}
		require.NoError(t, w.NoteEqualTexts(ctx, scope, variant, doc))

		at, untranslated := rnd.IntN(len(says)), -1
		switch rnd.IntN(3) {
		case 0:
			says, from = slices.Insert(says, at, word()), slices.Insert(from, at, -1)
			if rnd.IntN(2) == 0 {
				// The translated file lacks one of the texts with these words.
				for i, text := range says {
					if text == says[at] {
						untranslated = i
					}
				}
			}
		case 1:
			says, from = slices.Delete(says, at, at+1), slices.Delete(from, at, at+1)
		case 2:
			if text := word(); text != says[at] {
				says[at], from[at] = text, -1
			}
		}
		after := document(blocksOf(says, untranslated)...)
		after.Equal = func() []state.UnitState {
			noted, err := w.EqualTexts(ctx, scope, variant)
			require.NoError(t, err)
			return noted
		}
		names := state.Follow(records, after)

		type said struct{ text, verdict string }
		byUnit, had := map[string]state.UnitState{}, map[said]int{}
		for _, u := range records {
			byUnit[u.Unit] = u
		}
		for i, verdict := range verdicts {
			had[said{before[i], verdict}]++
		}
		for i, unit := range after.Units {
			recorded, ok := names.Recorded(unit)
			u := byUnit[recorded]
			is, was := u.Decision.ReviewState, ""
			if from[i] >= 0 {
				was = verdicts[from[i]]
			}
			if !ok || is == "" || !u.Fresh(after.Read(i)) {
				if was != "" {
					dropped++
				}
				continue
			}
			what := fmt.Sprintf("seed %d: %q with %q became %q, without a translation at %d: %q at %d is %s", seed, before, verdicts, says, untranslated, says[i], i, is)
			had[said{says[i], is}]--
			require.GreaterOrEqual(t, had[said{says[i], is}], 0, what+" once more")
			require.Contains(t, []string{"", is}, was, what)
			if is == was {
				kept++
			}
		}
	}
	t.Logf("%d verdicts stay with their text, %d wait for a person", kept, dropped)
	assert.Greater(t, kept, 5*dropped, "nearly every verdict stays with its text")
}

// The note of equal texts belongs to one checkout, document and variant. It is
// gone once the checkout reads a committed record again, whose names can be those
// of another branch.
func TestEqualTextsAreNoted(t *testing.T) {
	ctx := t.Context()
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here, there, nb := shared.checkout("here"), shared.checkout("there"), model.Variant("nb")
			yes, moor, sign := texts("Yes", "Ja"), texts("Moor the boat.", "Fortøy båten."), texts("Sign the list.", "Signer listen.")
			doc := document(moor, yes, yes, sign, texts("Call us.", "Ring oss."))
			units := func(w *state.WorkStore, scope string) string {
				t.Helper()
				noted, err := w.EqualTexts(ctx, scope, nb)
				require.NoError(t, err)
				var out []string
				for _, u := range noted {
					out = append(out, u.Unit)
				}
				return strings.Join(out, " ")
			}
			assert.Empty(t, units(here, "d-doc"))
			require.NoError(t, here.NoteEqualTexts(ctx, "d-doc", nb, doc))
			assert.Equal(t, "p#1 p#2 p#3 p#4", units(here, "d-doc"), "the equal texts and the ones beside them")
			assert.Empty(t, units(there, "d-doc"))
			assert.Empty(t, units(here, "d-other"))

			require.NoError(t, here.Put(ctx, decided(doc, 2, "approved")))
			require.NoError(t, here.Commit(ctx))
			assert.NotEmpty(t, units(here, "d-doc"), "a checkout that wrote its record keeps the note")
			readIn(t, shared, "here", here, nil)
			assert.Empty(t, units(here, "d-doc"))

			require.NoError(t, here.NoteEqualTexts(ctx, "d-doc", nb, doc))
			require.NoError(t, here.NoteEqualTexts(ctx, "d-doc", nb, document(moor, yes, sign)))
			assert.Empty(t, units(here, "d-doc"), "no text says the same any more")
		})
	}
}
