package state_test

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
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
		}, []string{"", "", "rejected"}, []string{"approved", "rejected"}, 1},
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
	// Another text has the same decision, so the rejection stays where it came in.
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
			assert.Equal(t, []string{"", "rejected", "approved"}, verdicts(t, here, after))

			readIn(t, shared, "there", there, approved)
			assert.Equal(t, []string{"", "rejected", "approved"}, verdicts(t, there, after),
				"nothing in the snapshot says that the rejection is another text's")
		})
	}
}

// The first of two equal texts has the key of the second here, and the view names
// its approval. In another checkout, where it has its old key, somebody rejects it
// or withdraws the approval. When this checkout reads its own record in again, the
// text has no verdict, and the approval is named.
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
					assert.Equal(t, []string{"", "", want[1]}, verdicts(t, here, asWritten(after)))
					assert.Equal(t, want, verdicts(t, there, before))
					assert.Equal(t, []string{"approved by ada"}, lost(t, here))
					assert.Equal(t, []string{"", "", want[1]}, verdicts(t, here, asWritten(after)))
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
