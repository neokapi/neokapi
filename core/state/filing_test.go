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
// does, and reads it in.
func readIn(t *testing.T, shared *sharedProject, name string, w *state.WorkStore, lines []state.UnitState) {
	t.Helper()
	require.NoError(t, state.WriteCommitted(shared.committed(name), lines))
	require.NoError(t, w.Import(t.Context()))
}

// Texts with one wording and one translation have different verdicts, and a
// paragraph is added above them, so each takes the key the next one had. The key
// holds the verdict on the next text already. Each text keeps its own verdict or
// has none: a rejection never answers as an approval, nor an approval as a
// rejection. The other checkout, which still has the texts where they were,
// keeps every verdict, and so does the branch without the paragraph.
func TestAFilingNeverChangesAVerdict(t *testing.T) {
	ctx := t.Context()
	open, stop := texts("Open", "Åpen"), texts("Stop", "Stopp")
	early, late := "2026-03-02T10:00:00Z", "2026-03-03T10:00:00Z"
	tests := []struct {
		name            string
		verdicts, times []string
		want            []string
	}{
		{"rejected first, and earlier", []string{"rejected", "approved"}, []string{early, late}, []string{"", "", "approved"}},
		{"rejected first, and later", []string{"rejected", "approved"}, []string{late, early}, []string{"", "", "approved"}},
		{"approved first, and earlier", []string{"approved", "rejected"}, []string{early, late}, []string{"", "", "rejected"}},
		{"approved first, and later", []string{"approved", "rejected"}, []string{late, early}, []string{"", "", "rejected"}},
		{"three in a row", []string{"rejected", "approved", "rejected"}, []string{early, late, early}, []string{"", "", "", "rejected"}},
		{"three that agree", []string{"approved", "approved", "approved"}, []string{early, late, early}, []string{"", "approved", "approved", "approved"}},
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
				want := append(slices.Clone(tc.want), "")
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
