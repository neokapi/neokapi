package state_test

import (
	"cmp"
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

// recordsOf lists what a checkout holds on the test document, by unit.
func recordsOf(t *testing.T, w *state.WorkStore) []state.UnitState {
	t.Helper()
	held, err := w.Priors(t.Context(), "d-doc")
	require.NoError(t, err)
	slices.SortFunc(held, func(a, b state.UnitState) int { return cmp.Compare(a.Unit, b.Unit) })
	return held
}

// entriesOf counts what the ledger holds on the test document.
func entriesOf(t *testing.T, w *state.WorkStore) int {
	t.Helper()
	entries, err := w.EntriesInScope(t.Context(), "d-doc")
	require.NoError(t, err)
	return len(entries)
}

// readIn replaces what a checkout has committed, as a switch to another branch
// does, and reads it in as `kapi store import` does: that takes the same lines in
// once more (ReadIn), which changes nothing, and writes the record out. It returns
// how many of the lines were left out.
func readIn(t *testing.T, shared *sharedProject, name string, w *state.WorkStore, lines []state.UnitState) int {
	t.Helper()
	require.NoError(t, state.WriteCommitted(shared.committed(name), lines))
	require.NoError(t, w.Import(t.Context()))
	records, entries := recordsOf(t, w), entriesOf(t, w)
	left, err := w.ReadIn(t.Context(), lines)
	require.NoError(t, err)
	require.Equal(t, records, recordsOf(t, w), "read in twice")
	require.Equal(t, entries, entriesOf(t, w), "read in twice")
	require.NoError(t, w.Commit(t.Context()))
	return left
}

// Texts with one wording and one translation have different verdicts, and a
// paragraph is added above them, so each takes the key the next one had. The key
// holds the verdict on the next text already. Each text keeps its own verdict. So
// does the other checkout, which still has the texts where they were, and so does
// the branch without the paragraph.
func TestAFilingNeverChangesAVerdict(t *testing.T) {
	ctx := t.Context()
	open, stop := texts("Open", "Åpen"), texts("Stop", "Stopp")
	early, late := "2026-03-02T10:00:00Z", "2026-03-03T10:00:00Z"
	tests := []struct {
		name            string
		verdicts, times []string
	}{
		{"rejected first, and earlier", []string{"rejected", "approved"}, []string{early, late}},
		{"rejected first, and later", []string{"rejected", "approved"}, []string{late, early}},
		{"approved first, and earlier", []string{"approved", "rejected"}, []string{early, late}},
		{"approved first, and later", []string{"approved", "rejected"}, []string{late, early}},
		{"three in a row", []string{"rejected", "approved", "rejected"}, []string{early, late, early}},
		{"three that agree", []string{"approved", "approved", "approved"}, []string{early, late, early}},
	}
	for _, tc := range tests {
		for name, shared := range ledgers(t) {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				var blocks []*model.Block
				for range tc.verdicts {
					blocks = append(blocks, open)
				}
				before := document(append(slices.Clone(blocks), stop)...)
				after := document(append(append([]*model.Block{texts("Welcome", "Velkommen")}, blocks...), stop)...)
				after.Written = written(before)
				here, there := shared.checkout("here"), shared.checkout("there")
				for _, w := range []*state.WorkStore{here, there} {
					for i, verdict := range tc.verdicts {
						require.NoError(t, w.Put(ctx, at(decided(before, i, verdict), verdict, tc.times[i])))
					}
					require.NoError(t, w.Commit(ctx))
				}
				own := append(slices.Clone(tc.verdicts), "")
				require.Equal(t, own, verdicts(t, here, before))
				require.Equal(t, append([]string{""}, own...), verdicts(t, here, after), "before the filing each has its own")
				old := recordsOf(t, there)

				refiled(t, here, after)
				after.Written = written(after)
				want := append([]string{""}, own...)
				assert.Equal(t, want, verdicts(t, here, after))
				assert.Equal(t, old, recordsOf(t, there), "in the other checkout")
				filed := recordsOf(t, here)
				require.NoError(t, here.Commit(ctx))
				assert.Equal(t, filed, recordsOf(t, here))

				readIn(t, shared, "here", here, old)
				assert.Equal(t, own, verdicts(t, here, before), "on the branch without the paragraph")
				readIn(t, shared, "here", here, filed)
				assert.Equal(t, want, verdicts(t, here, after), "and back on the branch with it")
				assert.Equal(t, old, recordsOf(t, there))

				// A new decision about the text above is about that text alone.
				last := len(tc.verdicts)
				require.NoError(t, here.Put(ctx, at(decided(after, 1, "approved"), "approved", "2026-03-04T10:00:00Z")))
				assert.Equal(t, append([]string{"", "approved"}, want[2:]...), verdicts(t, here, after))
				require.NoError(t, here.Put(ctx, at(decided(after, last, "approved"), "rejected", "2026-03-05T10:00:00Z")))
				assert.Equal(t, "rejected", verdicts(t, here, after)[last])
			})
		}
	}
}

// Two checkouts of one workspace file the same decisions, each in its turn.
// Neither changes what the other holds, and when both do it again nothing is
// written.
func TestTwoCheckoutsFileTheSameDecisions(t *testing.T) {
	ctx := t.Context()
	open := texts("Open", "Åpen")
	before := document(open, open, open)
	after := document(texts("Welcome", "Velkommen"), open, open, open)
	after.Written = written(before)
	for _, order := range [][]string{{"rejected", "approved", "rejected"}, {"approved", "rejected", "approved"}, {"rejected", "rejected", "approved"}} {
		for name, shared := range ledgers(t) {
			t.Run(fmt.Sprintf("%v/%s", order, name), func(t *testing.T) {
				checkouts := []*state.WorkStore{shared.checkout("here"), shared.checkout("there")}
				for _, w := range checkouts {
					for i, verdict := range order {
						require.NoError(t, w.Put(ctx, at(decided(before, i, verdict), verdict, fmt.Sprintf("2026-03-0%dT10:00:00Z", i+2))))
					}
				}
				refiled(t, checkouts[0], after)
				first := recordsOf(t, checkouts[0])
				refiled(t, checkouts[1], after)
				assert.Equal(t, first, recordsOf(t, checkouts[1]), "both hold the same")
				assert.Equal(t, first, recordsOf(t, checkouts[0]), "and the first is as it was")

				entries := entriesOf(t, checkouts[0])
				after := after
				after.Written = written(after)
				for range 10 {
					for _, w := range checkouts {
						refiled(t, w, after)
						assert.Equal(t, first, recordsOf(t, w))
					}
				}
				assert.Equal(t, entries, entriesOf(t, checkouts[0]), "nothing is written again")
			})
		}
	}
}

// Whatever is decided about texts that repeat, and whatever is added or removed,
// a filing gives no text a verdict it did not have. What the other checkout
// holds stays as it was, with who decided it and when, and so does what each
// branch holds when its record is read in again.
func TestFilingsOverRandomDocuments(t *testing.T) {
	ctx := t.Context()
	wordings := [][2]string{{"Open", "Åpen"}, {"Open", "Åpne"}, {"Stop", "Stopp"}}
	kept, waiting := 0, 0
	for seed := range uint64(40) {
		for name, shared := range ledgers(t) {
			t.Run(fmt.Sprintf("%d/%s", seed, name), func(t *testing.T) {
				rnd := rand.New(rand.NewPCG(seed, 1))
				any := func() *model.Block {
					if rnd.IntN(8) == 0 {
						return texts(fmt.Sprintf("Text %d", rnd.IntN(1000)), "Tekst")
					}
					w := wordings[rnd.IntN(len(wordings))]
					return texts(w[0], w[1])
				}
				var blocks []*model.Block
				for range 3 + rnd.IntN(5) {
					blocks = append(blocks, any())
				}
				day := 0
				decide := func(w *state.WorkStore, doc state.Document, i int) {
					day++
					verdict := []string{"approved", "rejected"}[rnd.IntN(2)]
					u := at(decided(doc, i, verdict), verdict, fmt.Sprintf("2026-03-01T10:%02d:%02dZ", rnd.IntN(60), day%60))
					u.Decision.By = []string{"ada", "bo"}[rnd.IntN(2)]
					require.NoError(t, w.Put(ctx, u))
				}
				here, there := shared.checkout("here"), shared.checkout("there")
				doc := document(blocks...)
				for i := range blocks {
					if rnd.IntN(4) > 0 {
						decide(here, doc, i)
					}
				}
				require.NoError(t, here.Commit(ctx))
				readIn(t, shared, "there", there, recordsOf(t, here))

				for step := range 4 {
					was, branch := doc, recordsOf(t, here)
					if rnd.IntN(3) == 0 && len(blocks) > 1 {
						i := rnd.IntN(len(blocks))
						blocks = slices.Delete(slices.Clone(blocks), i, i+1)
					} else {
						blocks = slices.Insert(slices.Clone(blocks), rnd.IntN(len(blocks)+1), any())
					}
					doc = document(blocks...)
					doc.Written = written(was)

					want, others := verdicts(t, here, doc), recordsOf(t, there)
					refiled(t, here, doc)
					doc.Written = written(doc)
					got := verdicts(t, here, doc)
					for i := range got {
						switch got[i] {
						case want[i]:
							kept++
						default:
							assert.Empty(t, got[i], "step %d, text %d had %q", step, i, want[i])
							waiting++
						}
					}
					require.Equal(t, others, recordsOf(t, there), "step %d, in the other checkout", step)
					entries := entriesOf(t, here)
					refiled(t, here, doc)
					require.Equal(t, got, verdicts(t, here, doc), "step %d, filed again", step)
					require.Equal(t, entries, entriesOf(t, here), "step %d, filed again", step)

					filed := recordsOf(t, here)
					require.NoError(t, here.Commit(ctx))
					readIn(t, shared, "here", here, branch)
					require.Equal(t, branch, recordsOf(t, here), "step %d, on the branch before the change", step)
					readIn(t, shared, "here", here, filed)
					require.Equal(t, filed, recordsOf(t, here), "step %d, and back", step)
				}
			})
		}
	}
	t.Logf("%d texts as before, %d wait for a person", kept, waiting)
	assert.Greater(t, kept, 10*waiting, "nearly every text is as it was")
}

// pinnedPair is a project of two checkouts whose document has two equal texts, the
// first approved by Ada and the second rejected by Bo. Here a paragraph was added
// above them and the decisions were filed, so the first text has the key under
// which the ledger has Bo's.
func pinnedPair(t *testing.T, shared *sharedProject) (here, there *state.WorkStore, before, after state.Document) {
	t.Helper()
	open := texts("Open", "Åpen")
	before, after = document(open, open), document(texts("Welcome", "Velkommen"), open, open)
	after.Written = written(before)
	here, there = shared.checkout("here"), shared.checkout("there")
	second := at(decided(before, 1, "rejected"), "rejected", "2026-03-02T10:00:00Z")
	second.Decision.By = "bo"
	for _, w := range []*state.WorkStore{here, there} {
		require.NoError(t, w.PutAll(t.Context(), []state.UnitState{decided(before, 0, "approved"), second}))
	}
	refiled(t, here, after)
	after.Written = written(after)
	require.Equal(t, []string{"", "approved", "rejected"}, verdicts(t, here, after))
	require.Equal(t, []string{"approved", "rejected"}, verdicts(t, there, before))
	return here, there, before, after
}

// What happens to a decision once its text has a key that the ledger knows for an
// equal text's.
func TestADecisionUnderAnotherTextsKey(t *testing.T) {
	const later = "2026-03-04T10:00:00Z"
	decide := func(t *testing.T, w *state.WorkStore, doc state.Document, i int, verdict string) {
		t.Helper()
		u := at(decided(doc, i, verdict), verdict, later)
		u.Decision.By = "cy"
		require.NoError(t, w.Put(t.Context(), u))
	}
	unitKey := func(unit string) state.Key {
		return state.Key{Scope: "d-doc", Unit: unit, Variant: model.Variant("nb")}
	}
	tests := []struct {
		name        string
		do          func(t *testing.T, here, there *state.WorkStore, before, after state.Document)
		here, there []string
		dropped     int
	}{
		{"withdrawn here", func(t *testing.T, here, _ *state.WorkStore, _, after state.Document) {
			require.NoError(t, here.Delete(t.Context(), unitKey(after.Units[1])))
		}, []string{"", "", "rejected"}, []string{"", "rejected"}, 0},
		{"rejected here", func(t *testing.T, here, _ *state.WorkStore, _, after state.Document) {
			decide(t, here, after, 1, "rejected")
		}, []string{"", "rejected", "rejected"}, []string{"rejected", "rejected"}, 0},
		{"the other text is decided again here", func(t *testing.T, here, _ *state.WorkStore, _, after state.Document) {
			decide(t, here, after, 2, "rejected")
		}, []string{"", "approved", "rejected"}, []string{"approved", "rejected"}, 0},
		{"withdrawn in the other checkout", func(t *testing.T, _, there *state.WorkStore, before, _ state.Document) {
			require.NoError(t, there.Delete(t.Context(), unitKey(before.Units[0])))
		}, []string{"", "", "rejected"}, []string{"", "rejected"}, 1},
		{"the other text is rejected again in the other checkout", func(t *testing.T, _, there *state.WorkStore, before, _ state.Document) {
			decide(t, there, before, 1, "rejected")
		}, []string{"", "approved", "rejected"}, []string{"approved", "rejected"}, 0},
		{"the other text is approved in the other checkout", func(t *testing.T, _, there *state.WorkStore, before, _ state.Document) {
			decide(t, there, before, 1, "approved")
		}, []string{"", "approved", "rejected"}, []string{"approved", "approved"}, 0},
	}
	for _, tt := range tests {
		for name, shared := range ledgers(t) {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				ctx := t.Context()
				here, there, before, after := pinnedPair(t, shared)
				tt.do(t, here, there, before, after)
				assert.Equal(t, tt.here, verdicts(t, here, after))
				assert.Equal(t, tt.there, verdicts(t, there, before), "in the other checkout")

				dropped, err := here.DropLost(ctx)
				require.NoError(t, err)
				require.Len(t, dropped, tt.dropped)
				if tt.dropped > 0 {
					assert.Equal(t, after.Units[1], dropped[0].State.Unit)
					assert.Equal(t, "ada", dropped[0].State.Decision.By)
					assert.False(t, dropped[0].Missing)
				}
				dropped, err = here.DropLost(ctx)
				require.NoError(t, err)
				assert.Empty(t, dropped, "named once")
				assert.Equal(t, tt.here, verdicts(t, here, after))
				assert.Equal(t, tt.there, verdicts(t, there, before))
			})
		}
	}
}

// Equal texts with one verdict show who decided each, and the tally counts each.
func TestEqualTextsKeepWhoDecidedThem(t *testing.T) {
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			open := texts("Open", "Åpen")
			before, after := document(open, open), document(texts("Welcome", "Velkommen"), open, open)
			after.Written = written(before)
			w := shared.checkout("here")
			byBo := at(decided(before, 1, "approved"), "approved", "2026-03-02T10:00:00Z")
			byBo.Decision.By = "bo"
			require.NoError(t, w.PutAll(ctx, []state.UnitState{decided(before, 0, "approved"), byBo}))
			refiled(t, w, after)

			held := recordsOf(t, w)
			require.Len(t, held, 2)
			assert.Equal(t, []string{"ada", "bo"}, []string{held[0].Decision.By, held[1].Decision.By})
			u, ok := w.Get(ctx, held[0].Key())
			require.True(t, ok)
			assert.Equal(t, held[0], u)
			tallies, err := w.GoverningTallies(ctx)
			require.NoError(t, err)
			require.Len(t, tallies, 1)
			assert.Equal(t, 2, tallies[0].Count)
		})
	}
}

// A checkout's view can name an entry that the ledger does not have, when the
// ledger was replaced. The text has no decision then, and never the one that
// answers under its key.
func TestADecisionWhoseEntryIsGone(t *testing.T) {
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			here, _, _, after := pinnedPair(t, shared)
			_, err := shared.db.ExecContext(ctx, `DELETE FROM unit_decision WHERE unit = 'p#1'`)
			require.NoError(t, err)
			want := []string{"", "", "rejected"}
			assert.Equal(t, want, verdicts(t, here, after))
			_, ok := here.Get(ctx, state.Key{Scope: "d-doc", Unit: "p#2", Variant: model.Variant("nb")})
			assert.False(t, ok)
			tallies, err := here.GoverningTallies(ctx)
			require.NoError(t, err)
			require.Len(t, tallies, 1)
			assert.Equal(t, "rejected", tallies[0].ReviewState)

			lost, err := here.DropLost(ctx)
			require.NoError(t, err)
			require.Len(t, lost, 1)
			assert.True(t, lost[0].Missing)
			assert.Equal(t, "p#2", lost[0].State.Unit)
			assert.NotEmpty(t, lost[0].State.TargetHash)
			assert.Equal(t, want, verdicts(t, here, after))
		})
	}
}

// A text takes a key under which the ledger has the opposite decision on an equal
// text that was removed before. The checkout does not have that text any more, so
// nothing says that the decision is not about this one. The text waits for a
// person, and its own decision is named.
func TestATextTakesTheKeyOfARemovedOne(t *testing.T) {
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			open, other := texts("Open", "Åpen"), texts("Open", "Åpne")
			first := document(open, open, other, open)
			second, third := document(open, other, open), document(open, open)
			second.Written, third.Written = written(first), written(second)
			w := shared.checkout("here")
			for i, verdict := range []string{"rejected", "rejected", "approved", "approved"} {
				u := at(decided(first, i, verdict), verdict, fmt.Sprintf("2026-03-0%dT10:00:00Z", i+1))
				require.NoError(t, w.Put(ctx, u))
			}
			refiled(t, w, second)
			second.Written = written(second)
			require.Equal(t, []string{"rejected", "approved", "approved"}, verdicts(t, w, second))

			held := recordsOf(t, w)
			require.Equal(t, []string{"rejected", "approved"}, verdicts(t, w, third))
			left := fileUnder(t, w, state.Follow(held, third))
			third.Written = written(third)
			assert.Equal(t, []string{"rejected", ""}, verdicts(t, w, third))
			require.Len(t, left, 1)
			assert.Equal(t, "p#2", left[0].Unit)
			assert.Equal(t, "approved", left[0].Decision.ReviewState)
		})
	}
}

// A text moves and is decided again. Another checkout then reads a snapshot from
// before both. A later rejection answers there. A later approval does not, because
// it replaces no rejection under a name the text had.
func TestASnapshotFromBeforeALaterDecision(t *testing.T) {
	for _, first := range []string{"approved", "rejected"} {
		for name, shared := range ledgers(t) {
			t.Run(first+"/"+name, func(t *testing.T) {
				moor := texts("Moor the boat.", "Fortøy båten.")
				before, after := document(moor), document(texts("Welcome", "Velkommen"), moor)
				here, there := shared.checkout("here"), shared.checkout("there")
				old := at(decided(before, 0, first), first, "2026-03-01T10:00:00Z")
				require.NoError(t, here.Put(t.Context(), old))
				refiled(t, here, after)
				again := map[string]string{"approved": "rejected", "rejected": "approved"}[first]
				require.NoError(t, here.Put(t.Context(), at(decided(after, 1, again), again, "2026-03-09T10:00:00Z")))
				require.NoError(t, state.WriteCommitted(shared.committed("there"), []state.UnitState{old}))
				require.NoError(t, there.Import(t.Context()))
				assert.Equal(t, []string{"rejected"}, verdicts(t, there, before))
			})
		}
	}
}

// lost lists the decisions a checkout names as lost, as verdict and person, and
// checks that it names each once.
func lost(t *testing.T, w *state.WorkStore) []string {
	t.Helper()
	dropped, err := w.DropLost(t.Context())
	require.NoError(t, err)
	var out []string
	for _, l := range dropped {
		out = append(out, l.State.Decision.ReviewState+" by "+l.State.Decision.By)
	}
	again, err := w.DropLost(t.Context())
	require.NoError(t, err)
	assert.Empty(t, again, "each is named once")
	return out
}

// A rejection comes in with the committed record, under the key its text has now.
// A snapshot from before it, under that key or the one the text had, does not bring
// the approval back.
func TestASnapshotFromBeforeAnImportedRejection(t *testing.T) {
	const early, late = "2026-03-01T10:00:00Z", "2026-03-09T10:00:00Z"
	moor, open := texts("Moor the boat.", "Fortøy båten."), texts("Open", "Åpen")
	above := texts("Welcome", "Velkommen")
	line := func(doc state.Document, i int, verdict, by, when string) state.UnitState {
		u := at(decided(doc, i, verdict), verdict, when)
		u.Decision.By = by
		return u
	}
	for name, shared := range ledgers(t) {
		t.Run("one text/"+name, func(t *testing.T) {
			before, after := document(moor), document(above, moor)
			here, there := shared.checkout("here"), shared.checkout("there")
			require.NoError(t, here.Put(t.Context(), line(before, 0, "approved", "ada", early)))
			refiled(t, here, after)
			readIn(t, shared, "there", there, []state.UnitState{line(after, 1, "rejected", "bo", late)})
			assert.Equal(t, []string{"", "rejected"}, verdicts(t, there, after))
			assert.Equal(t, []string{"", "rejected"}, verdicts(t, here, after))

			for at, doc := range map[int]state.Document{0: before, 1: after} {
				readIn(t, shared, "there", there, []state.UnitState{line(doc, at, "approved", "ada", early)})
				assert.Equal(t, "rejected", verdicts(t, there, doc)[at], "the snapshot names it %s", doc.Units[at])
				assert.Empty(t, lost(t, there))
			}
		})
	}
	// Another text has the same decision, so nothing says which of the two the
	// rejection is about. The other checkout names the approval it loses.
	for name, shared := range ledgers(t) {
		t.Run("equal texts approved at once/"+name, func(t *testing.T) {
			before, after := document(open, open), document(above, open, open)
			here, there := shared.checkout("here"), shared.checkout("there")
			require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
				line(before, 0, "approved", "ada", early), line(before, 1, "approved", "ada", early),
			}))
			refiled(t, here, after)
			approved := []state.UnitState{line(after, 1, "approved", "ada", early), line(after, 2, "approved", "ada", early)}
			readIn(t, shared, "there", there, []state.UnitState{line(after, 1, "rejected", "bo", late), approved[1]})
			assert.Equal(t, []string{"", "rejected", "approved"}, verdicts(t, there, after))
			assert.Equal(t, []string{"", "", "approved"}, verdicts(t, here, after))
			assert.Equal(t, []string{"approved by ada"}, lost(t, here))

			readIn(t, shared, "there", there, approved)
			assert.Equal(t, []string{"", "rejected", "approved"}, verdicts(t, there, after),
				"nothing in the snapshot says that the rejection is another text's")
		})
	}
}

// The first of two equal texts has the key of the second here, and the view names
// its approval. In another checkout, where it has its old key, somebody rejects it
// or withdraws the approval. The rejection answers here too, because the view names
// the approval it replaced. After a withdrawal the text has no verdict, and the
// approval is named. So does a checkout that knows this record alone. Reading the
// record in again changes none of that.
func TestASnapshotOfADecisionThatWasReplacedElsewhere(t *testing.T) {
	key := func(unit string) state.Key {
		return state.Key{Scope: "d-doc", Unit: unit, Variant: model.Variant("nb")}
	}
	open := texts("Open", "Åpen")
	before, after := document(open, open), document(texts("Welcome", "Velkommen"), open, open)
	after.Written = written(before)
	for _, when := range []string{"2026-03-01T10:00:00Z", "2026-03-05T10:00:00Z"} {
		for _, how := range []string{"rejected", "withdrawn", "withdrawn with the other one"} {
			for name, shared := range ledgers(t) {
				t.Run(when[:10]+"/"+how+"/"+name, func(t *testing.T) {
					here, there := shared.checkout("here"), shared.checkout("there")
					first := at(decided(before, 0, "approved"), "approved", when)
					second := at(decided(before, 1, "rejected"), "rejected", "2026-03-03T10:00:00Z")
					second.Decision.By = "bo"
					for _, w := range []*state.WorkStore{here, there} {
						require.NoError(t, w.PutAll(t.Context(), []state.UnitState{first, second}))
					}
					refiled(t, here, after)
					require.Equal(t, []string{"", "approved", "rejected"}, verdicts(t, here, asWritten(after)))
					require.NoError(t, here.Commit(t.Context()))
					lines, err := state.ReadCommitted(shared.committed("here"))
					require.NoError(t, err)
					require.Len(t, lines, 2)

					want := []string{"", "rejected"}
					switch how {
					case "rejected":
						u := at(decided(before, 0, "rejected"), "rejected", "2026-03-09T10:00:00Z")
						u.Decision.By = "cy"
						require.NoError(t, there.Put(t.Context(), u))
						want[0] = "rejected"
					case "withdrawn with the other one":
						require.NoError(t, there.Delete(t.Context(), key("p#2")))
						want[1] = ""
						fallthrough
					default:
						require.NoError(t, there.Delete(t.Context(), key("p#1")))
					}
					require.Equal(t, want, verdicts(t, there, before))

					// A line more, so the checkout reads its record in again.
					lines = append(lines, at(decided(document(texts("Sign the list.", "Signer lista.")), 0, "approved"), "approved", when))
					lines[2].Scope = "d-other"
					entries := entriesOf(t, there)
					replaced := 1
					if want[1] == "" {
						replaced = 2
					}
					assert.Equal(t, replaced, readIn(t, shared, "here", here, lines), "the lines left out")
					assert.Equal(t, entries, entriesOf(t, there), "the approval is not recorded again")
					fresh := shared.checkout("fresh")
					assert.Equal(t, replaced, readIn(t, shared, "fresh", fresh, lines), "the lines left out")
					assert.Equal(t, []string{"", "", want[1]}, verdicts(t, fresh, asWritten(after)))
					assert.Equal(t, []string{"approved by ada"}, lost(t, fresh))
					assert.Equal(t, []string{"", "", want[1]}, verdicts(t, fresh, asWritten(after)))

					assert.Equal(t, want, verdicts(t, there, before))
					assert.Equal(t, []string{"", want[0], want[1]}, verdicts(t, here, asWritten(after)))
					if want[0] == "" {
						assert.Equal(t, []string{"approved by ada"}, lost(t, here))
					} else {
						assert.Empty(t, lost(t, here))
					}
					assert.Equal(t, []string{"", want[0], want[1]}, verdicts(t, here, asWritten(after)))
				})
			}
		}
	}
}

// asWritten is doc after a run has written it.
func asWritten(doc state.Document) state.Document {
	doc.Written = written(doc)
	return doc
}

// A snapshot from before a decision was replaced loses nothing where what replaced
// it answers for the text.
func TestASnapshotFromBeforeAReplacementThatAnswers(t *testing.T) {
	by := func(who string, u state.UnitState) state.UnitState {
		u.Decision.By = who
		return u
	}
	for name, shared := range ledgers(t) {
		t.Run("rejected and approved again/"+name, func(t *testing.T) {
			moor := texts("Moor the boat.", "Fortøy båten.")
			before, after := document(moor), document(texts("Welcome", "Velkommen"), moor)
			here, there := shared.checkout("here"), shared.checkout("there")
			require.NoError(t, here.Put(t.Context(), decided(before, 0, "approved")))
			refiled(t, here, after)
			require.NoError(t, here.Put(t.Context(), by("bo", at(decided(after, 1, "rejected"), "rejected", "2026-03-02T10:00:00Z"))))
			require.NoError(t, here.Put(t.Context(), by("cy", at(decided(after, 1, "approved"), "approved", "2026-03-03T10:00:00Z"))))

			readIn(t, shared, "there", there, []state.UnitState{decided(after, 1, "approved")})
			held := recordsOf(t, there)
			require.Len(t, held, 1)
			assert.Equal(t, "cy", held[0].Decision.By)
			assert.Equal(t, "approved", held[0].Decision.ReviewState)
			assert.Empty(t, lost(t, there))
		})
	}
	for name, shared := range ledgers(t) {
		t.Run("the first of two equal texts rejected/"+name, func(t *testing.T) {
			here, _, _, after := pinnedPair(t, shared)
			line := recordsOf(t, here)
			require.NoError(t, here.Put(t.Context(), by("cy", at(decided(after, 1, "rejected"), "rejected", "2026-03-09T10:00:00Z"))))
			require.NoError(t, here.Commit(t.Context()))

			readIn(t, shared, "here", here, line)
			assert.Equal(t, []string{"", "rejected", "rejected"}, verdicts(t, here, after))
			assert.Equal(t, "cy", recordsOf(t, here)[0].Decision.By)
			assert.Empty(t, lost(t, here))
		})
	}
}

// The first of two equal texts has its approval under the key the second had, and
// the second is removed. The record of the checkout has nothing on the second any
// more, and the first keeps its approval when that record is read in again.
func TestAPinStaysAfterTheEqualTextIsRemoved(t *testing.T) {
	welcome, open := texts("Welcome", "Velkommen"), texts("Open", "Åpen")
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here, there, before, after := pinnedPair(t, shared)
			alone := document(welcome, open)
			require.NoError(t, here.LeaveOut(t.Context(), state.Key{Scope: "d-doc", Unit: after.Units[2], Variant: model.Variant("nb")}))
			require.Equal(t, []string{"", "approved"}, verdicts(t, here, asWritten(alone)))
			readIn(t, shared, "here", here, recordsOf(t, here))
			assert.Equal(t, []string{"", "approved"}, verdicts(t, here, asWritten(alone)))
			assert.Empty(t, lost(t, here))
			assert.Equal(t, []string{"approved", "rejected"}, verdicts(t, there, before))
		})
	}
}

// The same, and somebody decides the text that is left on another machine. The decision
// comes in with that record. It answers for this text in both checkouts, and the second
// text of the other one keeps its own, although the ledger has that under the same key.
func TestADecisionOnATextWhoseEqualTextIsRemoved(t *testing.T) {
	welcome, open := texts("Welcome", "Velkommen"), texts("Open", "Åpen")
	before, after, alone := document(open, open), document(welcome, open, open), document(welcome, open)
	for _, tt := range []struct{ first, second, decided string }{
		{"approved", "rejected", "approved"},
		{"approved", "rejected", "rejected"},
		{"rejected", "approved", "rejected"},
		{"rejected", "approved", "approved"},
	} {
		for name, shared := range ledgers(t) {
			t.Run(tt.first+"-"+tt.second+"/"+tt.decided+"/"+name, func(t *testing.T) {
				here, there := shared.checkout("here"), shared.checkout("there")
				given(t, before, 0, tt.first, "ada", "2026-03-01T10:00:00Z", here, there)
				given(t, before, 1, tt.second, "bo", "2026-03-02T10:00:00Z", here, there)
				moved := after
				moved.Written = written(before)
				refiled(t, here, moved)
				require.Equal(t, []string{"", tt.first, tt.second}, verdicts(t, here, asWritten(after)))
				require.NoError(t, here.LeaveOut(t.Context(), state.Key{Scope: "d-doc", Unit: after.Units[2], Variant: model.Variant("nb")}))

				line := at(decided(alone, 1, tt.decided), tt.decided, "2026-03-04T10:00:00Z")
				line.Decision.By = "cy"
				assert.Zero(t, readIn(t, shared, "here", here, []state.UnitState{line}))
				assert.Equal(t, "cy "+tt.decided, func(d state.Decision) string { return d.By + " " + d.ReviewState }(decisionsOn(t, here, asWritten(alone))[1]))
				assert.Equal(t, []string{tt.decided, tt.second}, verdicts(t, there, before), "in the other checkout")
			})
		}
	}
}

// A line that says more than the entry it stands for, such as a note, is the same
// decision. Once that is withdrawn, the line does not bring it back.
func TestASnapshotOfAWithdrawnDecision(t *testing.T) {
	doc := document(texts("Moor the boat.", "Fortøy båten."))
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here, there := shared.checkout("here"), shared.checkout("there")
			approved := decided(doc, 0, "approved")
			require.NoError(t, here.Put(t.Context(), approved))
			require.NoError(t, here.Delete(t.Context(), approved.Key()))
			approved.Decision.Note = "Checked with the harbor office."
			readIn(t, shared, "there", there, []state.UnitState{approved})
			assert.Equal(t, []string{""}, verdicts(t, there, doc))
			assert.Equal(t, []string{""}, verdicts(t, here, doc))
		})
	}
}

// A record comes in with another decision on the first of two equal texts, whose key has
// the second one's decision in this workspace. The record doesn't have the second text
// any more, so only the row of the checkout knows that. The new decision is the first
// text's, and a checkout that still has both under their old keys keeps what it had.
func TestALineOnATextWhoseKeyHasAnothersDecision(t *testing.T) {
	const early, late = "2026-03-01T10:00:00Z", "2026-03-04T10:00:00Z"
	opposite := map[string]string{"approved": "rejected", "rejected": "approved"}
	for _, theirs := range []string{"approved", "rejected"} {
		for name, shared := range ledgers(t) {
			t.Run(theirs+"/"+name, func(t *testing.T) {
				before, after := opens()
				here, old := shared.checkout("here"), shared.checkout("old")
				for _, w := range []*state.WorkStore{here, old} {
					note(t, w, before, before)
					given(t, before, 0, theirs, "ada", early, w)
					given(t, before, 1, opposite[theirs], "bo", early, w)
				}
				refiled(t, here, note(t, here, before, after))
				require.NoError(t, here.Commit(t.Context()))
				require.Equal(t, []string{"", theirs, opposite[theirs]}, verdicts(t, here, note(t, here, after, after)))

				line := at(decided(after, 1, theirs), theirs, late)
				line.Decision.By = "cy"
				require.NoError(t, state.WriteCommitted(shared.committed("here"), []state.UnitState{line}))
				require.NoError(t, here.Import(t.Context()))
				now := document(texts("Welcome", "Velkommen"), texts("Open", "Åpen"))
				assert.Equal(t, []string{"", theirs}, verdicts(t, here, now))
				assert.Equal(t, "cy", decisionsOn(t, here, now)[1].By)
				assert.Equal(t, opposite[theirs], verdicts(t, old, before)[1], "the second text in the other checkout")
				assert.Empty(t, lost(t, old))
			})
		}
	}
}

// A record with decisions on two equal texts comes into a workspace that has one such
// text. Nothing says which of the two that one is. A rejection doesn't replace its
// approval, but the approval doesn't stand beside it either, and kapi names it.
func TestTwoLinesMeetTheDecisionOfOneText(t *testing.T) {
	const early, late = "2026-03-01T10:00:00Z", "2026-03-04T10:00:00Z"
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			open := texts("Open", "Åpen")
			one, two := document(open), document(open, open)
			here, other := shared.checkout("here"), shared.checkout("other")
			given(t, one, 0, "approved", "ada", early, other)
			_, err := here.ReadIn(t.Context(), []state.UnitState{
				at(decided(two, 0, "rejected"), "rejected", late), at(decided(two, 1, "approved"), "approved", late),
			})
			require.NoError(t, err)
			assert.Equal(t, []string{"rejected", "approved"}, verdicts(t, here, two))
			assert.Equal(t, []string{""}, verdicts(t, other, one), "in the other checkout")
			assert.Equal(t, []string{"approved by ada"}, lost(t, other))
		})
	}
}

// Ada approves two equal texts in one moment, so the ledger can't tell the two decisions
// apart, but the rows of a checkout can. After the checkout read its own record back,
// what somebody decides next on either text gives the same as without that.
func TestTextsApprovedAtOnceStayApartInTheRecord(t *testing.T) {
	const early, late = "2026-03-01T10:00:00Z", "2026-03-04T10:00:00Z"
	above, open, sign := texts("Welcome", "Velkommen"), texts("Open", "Åpen"), texts("Sign the list.", "Signer listen.")
	before, after := document(open, open, sign), document(above, open, open, sign)
	next := []struct {
		where string
		doc   state.Document
		text  int
	}{{"here", after, 1}, {"here", after, 2}, {"old", before, 0}, {"old", before, 1}}
	for _, then := range next {
		for _, verdict := range []string{"approved", "rejected"} {
			got := map[bool]map[string][]string{}
			for _, readBack := range []bool{false, true} {
				got[readBack] = map[string][]string{}
				for name, shared := range ledgers(t) {
					checkouts := map[string]*state.WorkStore{"here": shared.checkout("here"), "old": shared.checkout("old")}
					here := checkouts["here"]
					for _, w := range checkouts {
						note(t, w, before, before)
						require.NoError(t, w.PutAll(t.Context(), []state.UnitState{
							at(decided(before, 0, "approved"), "approved", early), at(decided(before, 1, "approved"), "approved", early),
						}))
					}
					refiled(t, here, note(t, here, before, after))
					require.NoError(t, here.Commit(t.Context()))
					if readBack {
						lines, err := state.ReadCommitted(shared.committed("here"))
						require.NoError(t, err)
						require.NoError(t, state.WriteCommitted(shared.committed("here"), append(lines, at(decided(after, 3, "approved"), "approved", early))))
						require.NoError(t, here.Import(t.Context()))
					}
					now := note(t, here, after, after)
					require.Equal(t, []string{"approved", "approved"}, verdicts(t, here, now)[1:3])

					given(t, then.doc, then.text, verdict, "bo", late, checkouts[then.where])
					for _, d := range decisionsOn(t, here, now)[1:3] {
						got[readBack][name] = append(got[readBack][name], d.By+" "+d.ReviewState)
					}
				}
			}
			assert.Equal(t, got[false], got[true], "%s in %s, text %d", verdict, then.where, then.text)
		}
	}
}

// Without equal texts, everything under one key is about one text. A record that comes in
// with a later approval of it, which this workspace has under another key, therefore
// answers in every checkout that has the text under the key of the line.
func TestALineOfTheOnlyTextAnswersUnderItsKey(t *testing.T) {
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			open := texts("Open", "Åpen")
			alone, below := document(open), document(texts("Welcome", "Velkommen"), open)
			here, first, second := shared.checkout("here"), shared.checkout("first"), shared.checkout("second")
			given(t, alone, 0, "rejected", "bo", "2026-03-01T10:00:00Z", first)
			given(t, below, 1, "approved", "ada", "2026-03-04T10:00:00Z", second)
			line := at(decided(alone, 0, "approved"), "approved", "2026-03-04T10:00:00Z")
			line.Decision.By = "ada"
			_, err := here.ReadIn(t.Context(), []state.UnitState{line})
			require.NoError(t, err)
			for checkout, w := range map[string]*state.WorkStore{"here": here, "first": first} {
				assert.Equal(t, "ada", decisionsOn(t, w, alone)[0].By, checkout)
				assert.Equal(t, []string{"approved"}, verdicts(t, w, alone), checkout)
			}
		})
	}
}

// Two equal texts were rejected, and approved in one moment in another checkout. The
// approvals stand beside the rejections, each under its text's key. A third checkout that
// reads the record in ties each line to the approval under the line's own key, so what is
// decided there next is about the right text in both checkouts.
func TestARecordOfTextsApprovedAtOnce(t *testing.T) {
	const early, mid, late = "2026-03-01T10:00:00Z", "2026-03-02T10:00:00Z", "2026-03-04T10:00:00Z"
	open, sign := texts("Open", "Åpen"), texts("Sign the list.", "Signer listen.")
	doc := document(open, sign, open)
	for _, then := range []string{"withdrawn", "rejected", "approved"} {
		for _, text := range []int{0, 2} {
			for name, shared := range ledgers(t) {
				t.Run(fmt.Sprint(then, "/", text, "/", name), func(t *testing.T) {
					first, here, there := shared.checkout("first"), shared.checkout("here"), shared.checkout("there")
					for verdict, w := range map[string]*state.WorkStore{"rejected": first, "approved": here} {
						note(t, w, doc, doc)
						if verdict == "approved" {
							continue
						}
						given(t, doc, 0, verdict, "bo", early, w)
						given(t, doc, 2, verdict, "bo", early, w)
					}
					require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
						at(decided(doc, 0, "approved"), "approved", mid), at(decided(doc, 2, "approved"), "approved", mid),
					}))
					require.NoError(t, here.Commit(t.Context()))
					lines, err := state.ReadCommitted(shared.committed("here"))
					require.NoError(t, err)
					require.NoError(t, state.WriteCommitted(shared.committed("there"), lines))
					require.NoError(t, there.Import(t.Context()))
					refiled(t, there, note(t, there, doc, doc))
					require.Equal(t, []string{"approved", "", "approved"}, verdicts(t, there, doc))

					want := []string{"approved", "", "approved"}
					if then == "withdrawn" {
						want[text] = ""
						require.NoError(t, there.Delete(t.Context(), state.Key{Scope: "d-doc", Unit: doc.Units[text], Variant: model.Variant("nb")}))
					} else {
						want[text] = then
						given(t, doc, text, then, "cy", late, there)
					}
					assert.Equal(t, want, verdicts(t, there, doc))
					assert.Equal(t, want, verdicts(t, here, doc))
				})
			}
		}
	}
}

// A record comes in with the approval of a text, whose key has a later rejection. With an
// equal text in the record, the rejection can be about that one, and neither answers.
// Otherwise it is about this text. The approvals can be new to the ledger, when somebody
// made them on another machine.
func TestALineUnderTheKeyOfALaterRejection(t *testing.T) {
	const early, late = "2026-03-01T10:00:00Z", "2026-03-02T10:00:00Z"
	above, open, sign := texts("Welcome", "Velkommen"), texts("Open", "Åpen"), texts("Sign the list.", "Signer listen.")
	for what, tc := range map[string]struct {
		before, after state.Document
		want          []string
	}{
		"equal texts":                    {document(open, open, sign), document(above, open, sign, open), []string{"", "", "", "approved"}},
		"equal texts of another machine": {document(open, open, sign), document(above, open, sign, open), []string{"", "", "", "approved"}},
		"one text":                       {document(sign, open), document(above, open, sign), []string{"", "rejected", ""}},
	} {
		for name, shared := range ledgers(t) {
			t.Run(what+"/"+name, func(t *testing.T) {
				first, there := shared.checkout("first"), shared.checkout("there")
				var lines []state.UnitState
				for i, verdict := range tc.want {
					if verdict != "" {
						lines = append(lines, at(decided(tc.after, i, "approved"), "approved", early))
					}
				}
				if what != "one text" {
					lines = append(lines, at(decided(tc.after, 1, "approved"), "approved", early))
				}
				note(t, first, tc.before, tc.before)
				if what == "equal texts" {
					given(t, tc.before, 0, "approved", "ada", early, first)
				}
				given(t, tc.before, 1, "rejected", "bo", late, first)

				require.NoError(t, state.WriteCommitted(shared.committed("there"), lines))
				require.NoError(t, there.Import(t.Context()))
				refiled(t, there, note(t, there, tc.after, tc.after))
				assert.Equal(t, tc.want, verdicts(t, there, tc.after))
			})
		}
	}
}

// Two equal texts are approved in one moment. Another checkout has one of the two, with
// this translation on no other text, and rejects it. The rejection does not reach the
// second text, which the first checkout shows approved beside it.
func TestATextApprovedWithAnotherIsRejectedAlone(t *testing.T) {
	const early, late = "2026-03-01T10:00:00Z", "2026-03-04T10:00:00Z"
	open, other, sign := texts("Open", "Åpen"), texts("Open", "Åpne"), texts("Sign the list.", "Signer listen.")
	both, one := document(open, sign, open), document(open, sign, other)
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here, there := shared.checkout("here"), shared.checkout("there")
			note(t, here, both, both)
			require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
				at(decided(both, 0, "approved"), "approved", early), at(decided(both, 2, "approved"), "approved", early),
			}))
			given(t, one, 0, "approved", "ada", early, there)
			given(t, one, 0, "rejected", "bo", late, there)
			assert.Equal(t, "rejected", verdicts(t, there, one)[0])
			in := verdicts(t, here, both)
			assert.NotEqual(t, "approved", in[0])
			assert.Equal(t, "approved", in[2], "nobody rejected this one")
		})
	}
}

// Two equal texts are approved in one moment, and a paragraph goes above them, so the
// first has the key that the ledger has for the second. A new checkout takes over the
// record. The first approval is withdrawn or rejected, and does not stay there.
func TestARecordOfMovedTextsApprovedAtOnce(t *testing.T) {
	const early, late = "2026-03-01T10:00:00Z", "2026-03-04T10:00:00Z"
	above, open, sign := texts("Welcome", "Velkommen"), texts("Open", "Åpen"), texts("Sign the list.", "Signer listen.")
	before, after := document(open, open, sign), document(above, open, open, sign)
	for _, then := range []string{"withdrawn", "rejected"} {
		for text := 1; text <= 2; text++ {
			for name, shared := range ledgers(t) {
				t.Run(fmt.Sprint(then, "/", text, "/", name), func(t *testing.T) {
					here, there := shared.checkout("here"), shared.checkout("there")
					note(t, here, before, before)
					require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
						at(decided(before, 0, "approved"), "approved", early), at(decided(before, 1, "approved"), "approved", early),
					}))
					refiled(t, here, note(t, here, before, after))
					note(t, here, after, after)
					require.NoError(t, here.Commit(t.Context()))
					lines, err := state.ReadCommitted(shared.committed("here"))
					require.NoError(t, err)
					require.NoError(t, state.WriteCommitted(shared.committed("there"), lines))
					require.NoError(t, there.Import(t.Context()))
					refiled(t, there, note(t, there, after, after))
					note(t, there, after, after)
					require.Equal(t, []string{"", "approved", "approved", ""}, verdicts(t, there, after))

					if then == "withdrawn" {
						require.NoError(t, here.Delete(t.Context(), state.Key{Scope: "d-doc", Unit: after.Units[text], Variant: model.Variant("nb")}))
					} else {
						given(t, after, text, then, "bo", late, here)
					}
					assert.NotEqual(t, "approved", verdicts(t, there, after)[text])
				})
			}
		}
	}
}

// A line with a decision that the ledger has is no new entry, also where it says more
// than the entry does.
func TestALineWithAKnownDecisionAddsNoEntry(t *testing.T) {
	doc := document(texts("Open", "Åpen"))
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here, there := shared.checkout("here"), shared.checkout("there")
			given(t, doc, 0, "approved", "ada", "2026-03-01T10:00:00Z", here)
			line := recordsOf(t, here)[0]
			line.Decision.Note = "Read twice."
			for _, w := range []*state.WorkStore{here, there} {
				_, err := w.ReadIn(t.Context(), []state.UnitState{line})
				require.NoError(t, err)
				assert.Equal(t, 1, entriesOf(t, w))
				assert.Equal(t, []string{"approved"}, verdicts(t, w, doc))
			}
		})
	}
}

// Three equal texts are approved in one moment. A checkout that reads the record in
// removes a paragraph above them, so its second text has the key the first one had. A
// withdrawn approval does not stay in the other checkout, and a rejection of one text
// reaches no other.
func TestOneOfThreeTextsApprovedAtOnce(t *testing.T) {
	const early, late = "2026-03-01T10:00:00Z", "2026-03-04T10:00:00Z"
	above, open, sign := texts("Welcome", "Velkommen"), texts("Open", "Åpen"), texts("Sign the list.", "Signer listen.")
	before, after := document(above, open, open, sign, open), document(open, open, sign, open)
	for _, then := range []string{"withdrawn", "rejected"} {
		for _, text := range []int{0, 1, 3} {
			for name, shared := range ledgers(t) {
				t.Run(fmt.Sprint(then, "/", text, "/", name), func(t *testing.T) {
					here, there := shared.checkout("here"), shared.checkout("there")
					note(t, here, before, before)
					require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
						at(decided(before, 1, "approved"), "approved", early),
						at(decided(before, 2, "approved"), "approved", early),
						at(decided(before, 4, "approved"), "approved", early),
					}))
					require.NoError(t, here.Commit(t.Context()))
					lines, err := state.ReadCommitted(shared.committed("here"))
					require.NoError(t, err)
					require.NoError(t, state.WriteCommitted(shared.committed("there"), lines))
					require.NoError(t, there.Import(t.Context()))
					note(t, there, before, before)
					refiled(t, there, note(t, there, before, after))
					note(t, there, after, after)
					want := []string{"approved", "approved", "", "approved"}
					require.Equal(t, want, verdicts(t, there, after))

					if want[text] = then; then == "withdrawn" {
						want[text] = ""
						require.NoError(t, there.Delete(t.Context(), state.Key{Scope: "d-doc", Unit: after.Units[text], Variant: model.Variant("nb")}))
					} else {
						given(t, after, text, then, "bo", late, there)
					}
					assert.Equal(t, want, verdicts(t, there, after))
					for i, got := range verdicts(t, here, before)[1:] {
						if i == text && then == "withdrawn" {
							assert.Empty(t, got, "the withdrawn approval")
						} else if i != text {
							assert.NotEqual(t, "rejected", got, "nobody rejected this one")
						}
					}
				})
			}
		}
	}
}

// A checkout keeps its approvals of equal texts beside later ones that another checkout
// made under the same keys. A third checkout reads its record in, and each text has its
// own approval there: a rejection of one does not reach the other.
func TestARecordOfApprovalsWithLaterOnesUnderTheirKeys(t *testing.T) {
	const early, mid, later, late = "2026-03-01T10:00:00Z", "2026-03-02T10:00:00Z", "2026-03-03T10:00:00Z", "2026-03-04T10:00:00Z"
	above, open, sign := texts("Welcome", "Velkommen"), texts("Open", "Åpen"), texts("Sign the list.", "Signer listen.")
	before, after := document(open, open, sign, open), document(above, open, sign, open)
	for _, text := range []int{1, 3} {
		for name, shared := range ledgers(t) {
			t.Run(fmt.Sprint(text, "/", name), func(t *testing.T) {
				first, here, there := shared.checkout("first"), shared.checkout("here"), shared.checkout("there")
				note(t, here, before, before)
				require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
					at(decided(before, 0, "approved"), "approved", early),
					at(decided(before, 1, "approved"), "approved", early),
					at(decided(before, 3, "approved"), "approved", early),
				}))
				note(t, first, before, before)
				given(t, before, 3, "approved", "bo", mid, first)
				given(t, before, 1, "approved", "bo", later, first)
				refiled(t, here, note(t, here, before, after))
				require.NoError(t, here.Commit(t.Context()))
				lines, err := state.ReadCommitted(shared.committed("here"))
				require.NoError(t, err)
				require.NoError(t, state.WriteCommitted(shared.committed("there"), lines))
				require.NoError(t, there.Import(t.Context()))
				want := []string{"", "approved", "", "approved"}
				require.Equal(t, want, verdicts(t, here, after))
				require.Equal(t, want, verdicts(t, there, after))

				given(t, after, text, "rejected", "cy", late, here)
				want[text] = "rejected"
				assert.Equal(t, want, verdicts(t, here, after))
				got := verdicts(t, there, after)
				assert.NotEqual(t, "approved", got[text])
				assert.NotEqual(t, "rejected", got[4-text], "nobody rejected this one")
			})
		}
	}
}

// Three equal texts are approved in one moment, and another checkout withdraws the
// second approval. Here a paragraph above had moved the first two texts. Once it is
// gone, the second text has its old key again, and the withdrawal answers for it.
func TestAWithdrawnApprovalEndsWhereTheTextMovesBack(t *testing.T) {
	const early = "2026-03-01T10:00:00Z"
	above, open, sign := texts("Welcome", "Velkommen"), texts("Open", "Åpen"), texts("Sign the list.", "Signer listen.")
	before, after, three := document(open, open, sign), document(above, open, open, sign), document(open, open, open, sign)
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here, there := shared.checkout("here"), shared.checkout("there")
			note(t, there, three, three)
			require.NoError(t, there.PutAll(t.Context(), []state.UnitState{
				at(decided(three, 0, "approved"), "approved", early),
				at(decided(three, 1, "approved"), "approved", early),
				at(decided(three, 2, "approved"), "approved", early),
			}))
			note(t, here, before, before)
			require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
				at(decided(before, 0, "approved"), "approved", early),
				at(decided(before, 1, "approved"), "approved", early),
			}))
			refiled(t, here, note(t, here, before, after))
			note(t, here, after, after)
			require.Equal(t, []string{"", "approved", "approved", ""}, verdicts(t, here, after))

			require.NoError(t, there.Delete(t.Context(), state.Key{Scope: "d-doc", Unit: three.Units[1], Variant: model.Variant("nb")}))
			require.Equal(t, []string{"approved", "", "approved", ""}, verdicts(t, there, three))
			fileUnder(t, here, state.Follow(recordsOf(t, here), note(t, here, after, before)))
			assert.Empty(t, verdicts(t, here, before)[1], "the withdrawn approval")
		})
	}
}

// A checkout has its approvals of two equal texts, made in one moment, beside later ones
// under the same keys. Another checkout has the same approvals and a paragraph above, and
// rejects the second text. That rejection shows on no text of the first checkout.
func TestARejectionInDoubtLeavesThePinsOfOtherCheckouts(t *testing.T) {
	const early, mid, late = "2026-03-01T10:00:00Z", "2026-03-02T10:00:00Z", "2026-03-04T10:00:00Z"
	above, open, sign := texts("Welcome", "Velkommen"), texts("Open", "Åpen"), texts("Sign the list.", "Signer listen.")
	before, after := document(open, open, sign), document(above, open, open, sign)
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			first, here, there := shared.checkout("first"), shared.checkout("here"), shared.checkout("there")
			for i, w := range []*state.WorkStore{here, there} {
				doc := []state.Document{before, after}[i]
				note(t, w, doc, doc)
				require.NoError(t, w.PutAll(t.Context(), []state.UnitState{
					at(decided(doc, i, "approved"), "approved", early), at(decided(doc, i+1, "approved"), "approved", early),
				}))
			}
			note(t, first, before, before)
			given(t, before, 0, "approved", "bo", mid, first)
			given(t, before, 1, "approved", "bo", mid, first)
			require.Equal(t, []string{"approved", "approved", ""}, verdicts(t, here, before))

			given(t, after, 2, "rejected", "cy", late, there)
			assert.Equal(t, []string{"", "approved", "rejected", ""}, verdicts(t, there, after))
			assert.NotContains(t, verdicts(t, here, before), "rejected")
		})
	}
}

// Three equal texts are approved in one moment, and one approval is withdrawn. A record
// from before that has the third text under a new key. Another checkout can have rejected
// the second one, and its approval then stands beside that. If its own approval is the one that
// ended, the record has more approvals than are in force, and the third text has none.
func TestARecordWithMoreApprovalsThanAreInForce(t *testing.T) {
	const early = "2026-03-01T10:00:00Z"
	above, open, sign := texts("Welcome", "Velkommen"), texts("Open", "Åpen"), texts("Sign the list.", "Signer listen.")
	before, after := document(open, open, sign, open), document(open, open, above, sign, open)
	for _, text := range []int{0, 1, 3} {
		for _, beside := range []bool{false, true} {
			for name, shared := range ledgers(t) {
				t.Run(fmt.Sprint(text, "/", beside, "/", name), func(t *testing.T) {
					first, here, there := shared.checkout("first"), shared.checkout("here"), shared.checkout("there")
					note(t, here, before, before)
					if beside {
						given(t, before, 1, "rejected", "bo", "2026-02-01T10:00:00Z", first)
					}
					require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
						at(decided(before, 0, "approved"), "approved", early),
						at(decided(before, 1, "approved"), "approved", early),
						at(decided(before, 3, "approved"), "approved", early),
					}))
					require.NoError(t, here.Delete(t.Context(), state.Key{Scope: "d-doc", Unit: before.Units[text], Variant: model.Variant("nb")}))

					readIn(t, shared, "there", there, []state.UnitState{
						at(decided(after, 0, "approved"), "approved", early),
						at(decided(after, 1, "approved"), "approved", early),
						at(decided(after, 4, "approved"), "approved", early),
					})
					want := []string{"approved", "approved", "", "", "approved"}
					want[map[int]int{0: 0, 1: 1, 3: 4}[text]] = ""
					assert.Equal(t, want, verdicts(t, there, after))
				})
			}
		}
	}
}

// Two equal texts are rejected in one moment, and a third has a decision of its own. Two
// checkouts edit the document differently, and in each another one of the two gets the
// third's key. Each checkout reads its record in again, with one line more. A person
// approves the text in one checkout. The other checkout keeps the rejection of its own.
func TestTwoCheckoutsHaveDifferentTextsUnderOneKey(t *testing.T) {
	const early, late = "2026-03-01T10:00:00Z", "2026-03-04T10:00:00Z"
	open, above := texts("Open", "Åpen"), texts("Welcome", "Velkommen")
	list, boat, rope := texts("Sign the list.", "Signer listen."), texts("Moor the boat.", "Fortøy båten."), texts("Coil the rope.", "Kveil tauet.")
	before := document(open, list, open, boat, open, rope)
	docs := map[string]state.Document{
		"first":  document(above, above, above, above, open, list, boat, rope),
		"second": document(above, above, above, list, open, boat, rope),
	}
	line := map[string]int{"first": 5, "second": 3}
	for _, third := range []string{"approved", "rejected"} {
		for _, decides := range []string{"first", "second"} {
			for name, shared := range ledgers(t) {
				t.Run(fmt.Sprint(third, "/", decides, "/", name), func(t *testing.T) {
					checkouts := map[string]*state.WorkStore{"first": shared.checkout("first"), "second": shared.checkout("second")}
					for _, w := range checkouts {
						note(t, w, before, before)
						require.NoError(t, w.PutAll(t.Context(), []state.UnitState{
							at(decided(before, 0, "rejected"), "rejected", early), at(decided(before, 2, "rejected"), "rejected", early),
							at(decided(before, 4, third), third, early),
						}))
					}
					for where, w := range checkouts {
						refiled(t, w, note(t, w, before, docs[where]))
						note(t, w, docs[where], docs[where])
						require.NoError(t, w.Commit(t.Context()))
					}
					for where, w := range checkouts {
						lines, err := state.ReadCommitted(shared.committed(where))
						require.NoError(t, err)
						more := at(decided(docs[where], line[where], "approved"), "approved", early)
						require.NoError(t, state.WriteCommitted(shared.committed(where), append(lines, more)))
						require.NoError(t, w.Import(t.Context()))
						require.Equal(t, "rejected", verdicts(t, w, docs[where])[4])
					}

					given(t, docs[decides], 4, "approved", "bo", late, checkouts[decides])
					for where, w := range checkouts {
						want := "rejected"
						if where == decides {
							want = "approved"
						}
						assert.Equal(t, want, verdicts(t, w, docs[where])[4], where)
					}
				})
			}
		}
	}
}

// approvedAtOnce gives a checkout two equal texts and approves both in one moment, where
// another one has rejected a text of its own under the second key. The second approval
// stands beside that rejection.
func approvedAtOnce(t *testing.T, shared *sharedProject) (first, here *state.WorkStore, pair state.Document) {
	t.Helper()
	pair = document(texts("Open", "Åpen"), texts("Open", "Åpen"))
	first, here = shared.checkout("first"), shared.checkout("here")
	given(t, pair, 1, "rejected", "bo", "2026-02-01T10:00:00Z", first)
	note(t, here, pair, pair)
	require.NoError(t, here.PutAll(t.Context(), []state.UnitState{decided(pair, 0, "approved"), decided(pair, 1, "approved")}))
	require.Equal(t, []string{"approved", "approved"}, verdicts(t, here, pair))
	return first, here, pair
}

// said lists each decision with the person who made it.
func said(t *testing.T, w *state.WorkStore, doc state.Document) []string {
	t.Helper()
	var out []string
	for _, d := range decisionsOn(t, w, asWritten(doc)) {
		out = append(out, strings.TrimSpace(d.ReviewState+" "+d.By))
	}
	return out
}

func leaveOut(t *testing.T, w *state.WorkStore, unit string) {
	t.Helper()
	require.NoError(t, w.LeaveOut(t.Context(), state.Key{Scope: "d-doc", Unit: unit, Variant: model.Variant("nb")}))
}

// by returns the decision of a person on a text of doc.
func by(doc state.Document, i int, verdict, person, when string) state.UnitState {
	u := at(decided(doc, i, verdict), verdict, when)
	u.Decision.By = person
	return u
}

// Two equal texts were approved in one moment. A line under the key of the second one is
// about the second one, although the ledger has the first one's approval too.
func TestALineTakesTheApprovalUnderItsOwnKey(t *testing.T) {
	stop, open := texts("Stop", "Stopp"), texts("Open", "Åpen")
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			_, here, pair := approvedAtOnce(t, shared)
			moved, other := document(open, stop, open), document(stop, open)
			moved.Written = written(pair)
			refiled(t, here, moved)
			there := shared.checkout("there")
			readIn(t, shared, "there", there, []state.UnitState{decided(other, 1, "approved")})
			require.Equal(t, []string{"", "approved ada"}, said(t, there, other))

			given(t, moved, 0, "rejected", "cy", "2026-03-04T10:00:00Z", here)
			assert.Equal(t, []string{"rejected cy", "", "approved ada"}, said(t, here, moved))
			assert.Equal(t, []string{"", "approved ada"}, said(t, there, other))
		})
	}
}

// A text was approved under one key, and rejected later. A checkout that knows only the
// rejection, under another key, reads in a record from before it.
func TestAnEarlierLineUnderAnotherKeyLeavesTheRejection(t *testing.T) {
	open := texts("Open", "Åpen")
	was, now := document(open), document(texts("Welcome", "Velkommen"), open)
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here, there := shared.checkout("here"), shared.checkout("there")
			given(t, was, 0, "approved", "ada", "2026-03-01T10:00:00Z", here)
			given(t, was, 0, "rejected", "bo", "2026-03-02T10:00:00Z", here)
			readIn(t, shared, "there", there, []state.UnitState{by(now, 1, "rejected", "bo", "2026-03-02T10:00:00Z")})

			assert.Equal(t, 1, readIn(t, shared, "there", there, []state.UnitState{decided(now, 1, "approved")}))
			assert.Equal(t, []string{"", "rejected bo"}, said(t, there, now))
		})
	}
}

// A record says that somebody approved the first text again. Another checkout has only the
// second one, which was approved with it. That approval stays.
func TestAnApprovalInARecordIsAboutItsOwnText(t *testing.T) {
	stop, open := texts("Stop", "Stopp"), texts("Open", "Åpen")
	pair, alone, other := document(open, open), document(open), document(stop, open)
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here, there := shared.checkout("here"), shared.checkout("there")
			note(t, here, pair, pair)
			require.NoError(t, here.PutAll(t.Context(), []state.UnitState{decided(pair, 0, "approved"), decided(pair, 1, "approved")}))
			readIn(t, shared, "there", there, []state.UnitState{decided(other, 1, "approved")})
			leaveOut(t, here, pair.Units[1])

			readIn(t, shared, "here", here, []state.UnitState{by(alone, 0, "approved", "bo", "2026-03-04T10:00:00Z")})
			assert.Equal(t, []string{"approved bo"}, said(t, here, alone))
			assert.Equal(t, []string{"", "approved ada"}, said(t, there, other))
		})
	}
}

// Two equal texts were approved in one moment, and the first one is decided anew. No
// checkout has both any more. What stands beside the approval of the second one, and the
// approval itself where something says that it is another text's, stay as they are.
func TestADecisionOnOneOfTwoTextsApprovedAtOnce(t *testing.T) {
	stop, open := texts("Stop", "Stopp"), texts("Open", "Åpen")
	alone, other := document(open), document(stop, open)
	setUp := func(t *testing.T, shared *sharedProject) (first, here, there *state.WorkStore, pair state.Document) {
		first, here, pair = approvedAtOnce(t, shared)
		there = shared.checkout("there")
		readIn(t, shared, "there", there, []state.UnitState{decided(other, 1, "approved")})
		leaveOut(t, here, pair.Units[1])
		return first, here, there, pair
	}
	const later = "2026-03-04T10:00:00Z"
	for name, shared := range ledgers(t) {
		t.Run("approved again/"+name, func(t *testing.T) {
			first, here, _, pair := setUp(t, shared)
			given(t, alone, 0, "approved", "cy", later, here)
			assert.Equal(t, []string{"approved cy"}, said(t, here, alone))
			assert.Equal(t, []string{"", "rejected bo"}, said(t, first, pair), "the text under the second key was rejected")
		})
	}
	for name, shared := range ledgers(t) {
		t.Run("rejected in a record with the second one/"+name, func(t *testing.T) {
			_, _, there, pair := setUp(t, shared)
			late := shared.checkout("late")
			readIn(t, shared, "late", late, []state.UnitState{decided(alone, 0, "approved")})
			_, err := late.ReadIn(t.Context(), []state.UnitState{by(pair, 0, "rejected", "cy", later), decided(pair, 1, "approved")})
			require.NoError(t, err)
			assert.Equal(t, []string{"rejected cy", "approved ada"}, said(t, late, pair))
			assert.Equal(t, []string{"", "approved ada"}, said(t, there, other))
		})
	}
	for name, shared := range ledgers(t) {
		t.Run("rejected with a new text under the second key/"+name, func(t *testing.T) {
			_, here, there, pair := setUp(t, shared)
			require.NoError(t, here.PutAll(t.Context(), []state.UnitState{by(pair, 0, "rejected", "cy", later), by(pair, 1, "rejected", "cy", later)}))
			assert.Equal(t, []string{"rejected cy", "rejected cy"}, said(t, here, pair))
			assert.NotContains(t, said(t, there, other), "rejected cy", "nobody rejected this text")
		})
	}
}

// Of two decisions on one text in one batch, the last one answers in every checkout.
func TestTheLastDecisionOfABatchAnswersInAnotherCheckout(t *testing.T) {
	other := document(texts("Stop", "Stopp"), texts("Open", "Åpen"))
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			_, here, pair := approvedAtOnce(t, shared)
			there := shared.checkout("there")
			readIn(t, shared, "there", there, []state.UnitState{decided(other, 1, "approved")})
			require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
				by(pair, 1, "rejected", "cy", "2026-03-04T10:00:00Z"), by(pair, 1, "approved", "cy", "2026-03-04T10:00:00Z"),
			}))
			assert.Equal(t, []string{"approved ada", "approved cy"}, said(t, here, pair))
			assert.Equal(t, []string{"", "approved cy"}, said(t, there, other))
		})
	}
}
