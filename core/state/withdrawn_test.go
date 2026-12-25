package state_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// A text is decided, decided again, and the second decision is withdrawn. A snapshot
// from before any of that still has the first decision. The text shows no verdict
// after it is read in, in either checkout, whether other texts say the same or not.
func TestADecisionBeforeAWithdrawalStaysAway(t *testing.T) {
	open, sign := texts("Open", "Åpen"), texts("Sign the list.", "Signer lista.")
	docs := map[string]state.Document{"one text": document(open, sign), "equal texts": document(open, open)}
	for what, doc := range docs {
		for _, first := range []string{"approved", "rejected"} {
			for _, second := range []string{"approved", "rejected"} {
				for _, how := range []string{"read in", "import"} {
					for name, shared := range ledgers(t) {
						t.Run(what+"/"+first+"-"+second+"/"+how+"/"+name, func(t *testing.T) {
							here, there := shared.checkout("here"), shared.checkout("there")
							for _, w := range []*state.WorkStore{here, there} {
								require.NoError(t, w.NoteEqualTexts(t.Context(), "d-doc", model.Variant("nb"), doc))
							}
							put := func(verdict, when string, checkouts ...*state.WorkStore) {
								for _, w := range checkouts {
									require.NoError(t, w.Put(t.Context(), at(decided(doc, 0, verdict), verdict, when)))
								}
							}
							put(first, "2026-03-01T10:00:00Z", here, there)
							require.NoError(t, here.Commit(t.Context()))
							lines, err := state.ReadCommitted(shared.committed("here"))
							require.NoError(t, err)
							require.Len(t, lines, 1)
							put(second, "2026-03-02T10:00:00Z", here, there)
							require.NoError(t, here.Delete(t.Context(), state.Key{Scope: "d-doc", Unit: doc.Units[0], Variant: model.Variant("nb")}))
							require.Empty(t, verdicts(t, here, doc)[0])

							for checkout, w := range map[string]*state.WorkStore{"here": here, "there": there} {
								if how == "read in" {
									var left int
									left, err = w.ReadIn(t.Context(), slices.Clone(lines))
									assert.Equal(t, 1, left, "left out in %s", checkout)
								} else {
									require.NoError(t, w.Commit(t.Context()))
									require.NoError(t, state.WriteCommitted(shared.committed(checkout), slices.Clone(lines)))
									err = w.Import(t.Context())
								}
								require.NoError(t, err)
								assert.Empty(t, verdicts(t, w, doc)[0], checkout)
							}
							assert.Empty(t, verdicts(t, here, doc)[0], "here, after there read it in")
						})
					}
				}
			}
		}
	}
}

// Ada and Bo approve the same text in two checkouts, so the second one keeps Ada's
// approval by a pin. In a third checkout, which took over Ada's record, the text has got
// another key when her approval is withdrawn, rejected or given again. The second
// checkout follows, and Bo's own approval stays.
func TestAnEndedDecisionLeavesTheTextUnderItsOldKey(t *testing.T) {
	const early, mid, late = "2026-03-01T10:00:00Z", "2026-03-02T10:00:00Z", "2026-03-04T10:00:00Z"
	for _, then := range []string{"withdrawn", "rejected", "approved"} {
		for _, first := range []string{"approved", "rejected"} {
			for name, shared := range ledgers(t) {
				t.Run(first+", then "+then+"/"+name, func(t *testing.T) {
					open, sign, above := texts("Open", "Åpen"), texts("Sign the list.", "Signer listen."), texts("Welcome", "Velkommen")
					before, after := document(open, sign, open), document(open, above, sign, open)
					ada, bo, old := shared.checkout("ada"), shared.checkout("bo"), shared.checkout("old")
					for _, w := range []*state.WorkStore{ada, bo} {
						note(t, w, before, before)
					}
					given(t, before, 2, first, "ada", early, ada)
					given(t, before, 2, first, "bo", mid, bo)
					require.NoError(t, ada.Commit(t.Context()))
					lines, err := state.ReadCommitted(shared.committed("ada"))
					require.NoError(t, err)
					require.NoError(t, state.WriteCommitted(shared.committed("old"), lines))
					require.NoError(t, old.Import(t.Context()))
					note(t, old, before, before)
					require.Equal(t, "ada", decisionsOn(t, old, before)[2].By)

					now := note(t, ada, before, after)
					refiled(t, ada, now)
					now = note(t, ada, after, after)
					want := then
					if then == "withdrawn" {
						want = ""
						require.NoError(t, ada.Delete(t.Context(), state.Key{Scope: "d-doc", Unit: "p#4", Variant: model.Variant("nb")}))
					} else {
						given(t, after, 3, then, "ada", late, ada)
					}
					assert.Equal(t, []string{"", "", "", want}, verdicts(t, ada, now), "where it was decided")
					if first == "rejected" && then == "approved" {
						want = "rejected" // An approval doesn't reach the names a rejection had before.
					}
					assert.Equal(t, []string{"", "", want}, verdicts(t, old, before), "under the old key")
					assert.Equal(t, "bo", decisionsOn(t, bo, before)[2].By, "Bo's own")
				})
			}
		}
	}
}
