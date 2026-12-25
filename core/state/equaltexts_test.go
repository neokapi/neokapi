package state_test

import (
	"errors"
	"fmt"
	"io/fs"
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

// The note says what the equal texts held when they were noted, and one of them can
// have another translation since, or none that the reader found. When the texts have
// moved as well, nothing says whose translation is whose. Verdicts that differ then
// answer for neither text, and each is named.
func TestAnEqualTextHasAnotherTranslationSinceTheNote(t *testing.T) {
	ctx := t.Context()
	sign, vest, again, open := texts("Sign the list.", "Signer listen."), texts("Wear a vest.", "Bruk vest."), texts("Wear a vest.", "Ha på vest."), texts("Wear a vest.", "")
	before := document(sign, vest, vest)
	for name, tc := range map[string]struct {
		after   state.Document
		decided []string
		want    []string
	}{
		"the first, approved and rejected":  {document(open, sign, again, vest), []string{"approved", "rejected"}, []string{"", ""}},
		"the first, only the second":        {document(open, sign, again, vest), []string{"", "rejected"}, []string{"", ""}},
		"the second, rejected and approved": {document(open, sign, vest, again), []string{"rejected", "approved"}, []string{"", ""}},
		"the second, only the second":       {document(open, sign, vest, again), []string{"", "rejected"}, []string{"", ""}},
		"none found for the second":         {document(open, sign, vest, open), []string{"approved", "rejected"}, []string{"", ""}},
		"none found, only the first":        {document(open, sign, vest, open), []string{"approved", ""}, []string{"", ""}},
		"the first, both approved":          {document(open, sign, again, vest), []string{"approved", "approved"}, []string{"", "approved"}},
		"the texts have not moved":          {document(sign, again, vest), []string{"approved", "rejected"}, []string{"", "rejected"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSharedProject(t).checkout("here")
			var units []state.UnitState
			dropped := []string{}
			for i, verdict := range tc.decided {
				if verdict != "" {
					units = append(units, decided(before, 1+i, verdict))
					dropped = append(dropped, before.Units[1+i])
				}
			}
			require.NoError(t, w.PutAll(ctx, units))
			require.NoError(t, w.NoteEqualTexts(ctx, "d-doc", model.Variant("nb"), before))
			tc.after.Equal = func() []state.UnitState {
				noted, err := w.EqualTexts(ctx, "d-doc", model.Variant("nb"))
				require.NoError(t, err)
				return noted
			}
			got := verdicts(t, w, tc.after)
			assert.Equal(t, tc.want, got[len(got)-2:])
			held, err := w.Priors(ctx, "d-doc")
			require.NoError(t, err)
			if slices.Max(tc.want) != "" {
				dropped = nil
			}
			assert.ElementsMatch(t, dropped, state.Follow(held, tc.after).Unsettled())
		})
	}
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

// A decided text gets another translation, as a rejected one does when it is drafted
// again. Then texts are added above, and a text that still has the first translation
// takes its key. The decision was on the other text, so it shows none.
func TestATextTakesTheKeyOfOneTranslatedAgain(t *testing.T) {
	sign, list, stop := texts("Sign the list.", "Signer listen."), texts("Check the list.", "Sjekk listen."), texts("Stop", "Stopp")
	open, drafted, typed, above := texts("Open", "Åpen"), texts("Open", "Åpne"), texts("Open", "Åpent"), texts("Welcome", "Velkommen")
	for _, tt := range []struct {
		name          string
		before, after []*model.Block
	}{
		{"two others", []*model.Block{sign, open, open, list, drafted, stop}, []*model.Block{above, sign, open, above, open, list, drafted, stop}},
		{"two others, one typed over", []*model.Block{sign, open, open, list, drafted, stop}, []*model.Block{above, sign, open, above, open, list, typed, stop}},
		{"one other", []*model.Block{sign, open, drafted, stop}, []*model.Block{above, sign, open, drafted, stop}},
		{"one other, one typed over", []*model.Block{sign, open, drafted, stop}, []*model.Block{above, sign, open, typed, stop}},
		{"one other, next to nothing", []*model.Block{open, drafted}, []*model.Block{above, open, typed}},
		{"one other below", []*model.Block{sign, drafted, list, open}, []*model.Block{sign, open}},
	} {
		for _, verdict := range []string{"approved", "rejected"} {
			for name, shared := range ledgers(t) {
				t.Run(tt.name+"/"+verdict+"/"+name, func(t *testing.T) {
					here := shared.checkout("here")
					i := slices.Index(tt.before, drafted)
					first := slices.Clone(tt.before)
					first[i] = open
					given(t, document(first...), i, verdict, "ada", "2026-03-01T10:00:00Z", here)
					before := document(tt.before...)
					note(t, here, before, before)
					now := note(t, here, before, document(tt.after...))
					assert.Equal(t, make([]string, len(tt.after)), verdicts(t, here, now))
					refiled(t, here, now)
					assert.Equal(t, make([]string, len(tt.after)), verdicts(t, here, note(t, here, now, now)))
				})
			}
		}
	}
}

// One of the equal texts is rejected and another approved. Then the approved one is
// written anew, and so is one nobody decided. The approval doesn't pass to a text that
// is left, neither here nor in a checkout that takes over the document and its record.
func TestAnEqualTextIsWrittenAnew(t *testing.T) {
	sign, open, stop, above := texts("Sign the list.", "Signer listen."), texts("Open", "Åpen"), texts("Stop", "Stopp"), texts("Welcome", "Velkommen")
	anew := []*model.Block{texts("Open the hatch.", "Åpne luka."), texts("Open the door.", "Åpne døra.")}
	const left, written, undecided = 'l', 'w', 'u'
	for _, tt := range []struct{ left, written string }{{"rejected", "approved"}, {"approved", "rejected"}, {"", "approved"}, {"", "rejected"}, {"rejected", "rejected"}} {
		for _, order := range []string{"lw", "wl", "ulsw", "uwsl", "lusw", "lwsu", "wsul", "wlsu"} {
			for name, shared := range ledgers(t) {
				t.Run(fmt.Sprintf("%s left, %s written anew/%s/%s", tt.left, tt.written, order, name), func(t *testing.T) {
					here := shared.checkout("here")
					before, after := []*model.Block{sign}, []*model.Block{sign}
					at := map[rune]int{}
					for _, kind := range order {
						at[kind] = len(before)
						switch kind {
						case left:
							before, after = append(before, open), append(after, open)
						case written:
							before, after = append(before, open), append(after, anew[0])
						case undecided:
							before, after = append(before, open), append(after, anew[1])
						default:
							before, after = append(before, stop), append(after, stop)
						}
					}
					was, is, moved := document(before...), document(after...), document(append([]*model.Block{above}, after...)...)
					note(t, here, was, was)
					given(t, was, at[left], tt.left, "ada", "2026-03-01T10:00:00Z", here)
					given(t, was, at[written], tt.written, "bo", "2026-03-02T10:00:00Z", here)
					// Ada's stays, or it is named as lost. No text shows Bo's.
					check := func(w *state.WorkStore, doc state.Document, step string) {
						t.Helper()
						for n, d := range decisionsOn(t, w, doc) {
							if d.ReviewState != "" {
								assert.Equal(t, []any{at[left], "ada"}, []any{n - len(doc.Units) + len(after), d.By}, step)
							}
						}
					}
					now := note(t, here, was, is)
					check(here, now, "written anew")
					refiled(t, here, now)
					now = note(t, here, is, is)
					check(here, now, "filed")
					refiled(t, here, now)
					check(here, note(t, here, is, is), "filed again")
					check(here, note(t, here, is, moved), "moved")

					require.NoError(t, here.Commit(t.Context()))
					lines, err := state.ReadCommitted(shared.committed("here"))
					if errors.Is(err, fs.ErrNotExist) {
						return
					}
					require.NoError(t, err)
					clone := newSharedProject(t).checkout("clone")
					_, err = clone.ReadIn(t.Context(), lines)
					require.NoError(t, err)
					check(clone, is, "in a clone")
				})
			}
		}
	}
}
