package state_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// pair is a block with a source and a Norwegian translation.
func pair(source, target []model.Run) *model.Block {
	b := model.NewRunsBlock("b", source)
	if target != nil {
		b.SetTargetRuns("nb", target)
	}
	return b
}

func texts(source, target string) *model.Block {
	if target == "" {
		return pair(text(source), nil)
	}
	return pair(text(source), text(target))
}

func text(s string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: s}}} }

// linked is a text whose last word is a link to href.
func linked(before, word, href string) []model.Run {
	return []model.Run{
		{Text: &model.TextRun{Text: before}},
		{PcOpen: &model.PcOpenRun{ID: "1", Type: "link:hyperlink", Attrs: map[string]string{"href": href}}},
		{Text: &model.TextRun{Text: word}},
		{PcClose: &model.PcCloseRun{ID: "1", Type: "link:hyperlink"}},
	}
}

// document is a read of blocks whose keys count them.
func document(blocks ...*model.Block) state.Document {
	d := state.Document{Read: func(i int) state.Reading { return state.ReadTarget(blocks[i], "nb", "en") }}
	for i := range blocks {
		d.Units = append(d.Units, fmt.Sprintf("p#%d", i+1))
	}
	return d
}

// decided records a verdict on block i of a document.
func decided(d state.Document, i int, verdict string) state.UnitState {
	r := d.Read(i)
	status := model.TargetStatusEstablished
	if verdict == "rejected" {
		status = model.TargetStatusDraft
	}
	return state.UnitState{
		Scope: "d-doc", Unit: d.Units[i], Variant: model.Variant("nb"), Status: status,
		Basis: r.Basis, ContentHash: r.ContentHash, Revision: r.Revision, TargetHash: r.TargetHash,
		Decision: state.Decision{ReviewState: verdict, By: "ada", At: "2026-03-01T10:00:00Z"},
		Updated:  "2026-03-01T10:00:00Z",
	}
}

func recordedKeys(n state.Names, d state.Document) []string {
	var out []string
	for _, unit := range d.Units {
		was, ok := n.Recorded(unit)
		if !ok {
			was = "-"
		}
		out = append(out, was)
	}
	return out
}

func TestFollowFindsEachRecordsText(t *testing.T) {
	a, b, c := texts("Moor the boat.", "Fortøy båten."), texts("Unload the crates.", "Loss kassene."), texts("Sign the list.", "Signer listen.")
	before := document(a, b, c)
	records := []state.UnitState{decided(before, 0, "approved"), decided(before, 1, "rejected"), decided(before, 2, "approved")}

	t.Run("nothing moved", func(t *testing.T) {
		n := state.Follow(records, before)
		assert.False(t, n.Moved())
		assert.Equal(t, []string{"p#1", "p#2", "p#3"}, recordedKeys(n, before))
	})
	t.Run("a text above", func(t *testing.T) {
		after := document(texts("Wear a vest.", "Bruk vest."), a, b, c)
		n := state.Follow(records, after)
		assert.True(t, n.Moved())
		assert.Equal(t, []string{"-", "p#1", "p#2", "p#3"}, recordedKeys(n, after))
		now, ok := n.Now("p#3")
		assert.True(t, ok)
		assert.Equal(t, "p#4", now)
	})
	t.Run("a text gone", func(t *testing.T) {
		after := document(b, c)
		n := state.Follow(records, after)
		assert.Equal(t, []string{"p#2", "p#3"}, recordedKeys(n, after))
		_, ok := n.Now("p#1")
		assert.False(t, ok, "the document no longer holds the text")
	})
	t.Run("records made before revisions", func(t *testing.T) {
		old := []state.UnitState{records[0], records[1], records[2]}
		for i := range old {
			old[i].Basis, old[i].Revision = "", ""
		}
		after := document(texts("Wear a vest.", "Bruk vest."), a, b, c)
		assert.Equal(t, []string{"-", "p#1", "p#2", "p#3"}, recordedKeys(state.Follow(old, after), after))
	})
}

// A text with another link is another text, though it reads the same.
func TestFollowComparesTheCodes(t *testing.T) {
	was := pair(linked("Read the ", "manual", "https://example.org/a"), linked("Les ", "håndboken", "https://example.org/a"))
	other := pair(linked("Read the ", "manual", "https://example.org/b"), linked("Les ", "håndboken", "https://example.org/b"))
	records := []state.UnitState{decided(document(was), 0, "approved")}

	after := document(texts("New.", "Ny."), other, was)
	assert.Equal(t, []string{"-", "p#2", "p#1"}, recordedKeys(state.Follow(records, after), after),
		"the approval goes to the text with its own link")

	// The text with the other link has the same key as the record, which then
	// answers for nothing there.
	n := state.Follow(records, document(other))
	recorded, ok := n.Recorded("p#1")
	require.True(t, ok)
	assert.Equal(t, "p#1", recorded)
	assert.False(t, records[0].Fresh(document(other).Read(0)))
}

func TestFollowPreReviews(t *testing.T) {
	a, b, c := texts("Moor the boat.", "Fortøy båten."), texts("Unload the crates.", "Loss kassene."), texts("Sign the list.", "Signer listen.")
	before := document(a, b, c)
	r := before.Read(1)
	records := []state.UnitState{
		decided(before, 0, "approved"),
		{Scope: "d-doc", Unit: "p#2", Variant: model.Variant("nb"), AIReview: &state.AIReview{Score: 80, Revision: r.Revision, TargetHash: r.TargetHash}},
		decided(before, 2, "approved"),
	}
	after := document(texts("Wear a vest.", "Bruk vest."), a, b, c)
	assert.Equal(t, []string{"-", "p#1", "p#2", "p#3"}, recordedKeys(state.Follow(records, after), after))
}

// Refile writes each decision again under the key its text has now, as it was
// made: by the same person, at the same time.
func TestRefileKeepsWhoDecidedAndWhen(t *testing.T) {
	ctx := t.Context()
	a, b, c := texts("Moor the boat.", "Fortøy båten."), texts("Unload the crates.", "Loss kassene."), texts("Sign the list.", "Signer listen.")
	before := document(a, b, c)
	after := document(texts("Wear a vest.", "Bruk vest."), a, b, c)

	direct, _ := openWork(t)
	shared := newSharedProject(t)
	for name, w := range map[string]*state.WorkStore{"direct": direct, "journaled": shared.checkout("one")} {
		t.Run(name, func(t *testing.T) {
			made := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
			w.SetClock(func() time.Time { return made })
			first := decided(before, 1, "rejected")
			first.Revision, first.TargetHash = "r:0000000000000001", "earlier draft"
			require.NoError(t, w.PutAll(ctx, []state.UnitState{decided(before, 0, "approved"), first}))
			require.NoError(t, w.PutAll(ctx, []state.UnitState{decided(before, 1, "rejected"), decided(before, 2, "approved")}))
			_, err := w.NoteRepeatedDraft(ctx, state.Key{Scope: "d-doc", Unit: "p#2", Variant: model.Variant("nb")}, before.Read(1).Basis)
			require.NoError(t, err)
			w.SetClock(func() time.Time { return made.Add(48 * time.Hour) })

			held, err := w.Priors(ctx, "d-doc")
			require.NoError(t, err)
			names := state.Follow(held, after)
			require.True(t, names.Moved())
			require.NoError(t, w.Refile(ctx, "d-doc", model.Variant("nb"), names))

			for i, verdict := range []string{"", "approved", "rejected", "approved"} {
				got, ok := w.Get(ctx, state.Key{Scope: "d-doc", Unit: after.Units[i], Variant: model.Variant("nb")})
				if verdict == "" {
					assert.False(t, ok, "the new text has no decision")
					continue
				}
				require.True(t, ok, after.Units[i])
				assert.Equal(t, verdict, got.Decision.ReviewState)
				assert.Equal(t, "ada", got.Decision.By)
				assert.Equal(t, "2026-03-01T10:00:00Z", got.Decision.At)
				assert.True(t, got.Fresh(after.Read(i)), "the decision applies to the text beside it")
			}

			entries, err := w.Entries(ctx, state.Key{Scope: "d-doc", Unit: "p#3", Variant: model.Variant("nb")})
			require.NoError(t, err)
			drafts := 0
			for _, e := range entries {
				assert.True(t, e.Recorded.Equal(made), "the entry keeps its time")
				if e.State.Decision.ReviewState == "rejected" {
					drafts++
				}
			}
			assert.Equal(t, 2, drafts, "the rejection of the earlier draft came along")
			n, err := w.RepeatedDrafts(ctx, state.Key{Scope: "d-doc", Unit: "p#3", Variant: model.Variant("nb")}, before.Read(1).Basis)
			require.NoError(t, err)
			assert.Equal(t, 1, n)

			// Filed under the names of now, nothing is left to move.
			held, err = w.Priors(ctx, "d-doc")
			require.NoError(t, err)
			assert.Len(t, held, 3)
			assert.False(t, state.Follow(held, after).Moved())

			// The text above goes away again, and everything returns.
			names = state.Follow(held, before)
			require.NoError(t, w.Refile(ctx, "d-doc", model.Variant("nb"), names))
			held, err = w.Priors(ctx, "d-doc")
			require.NoError(t, err)
			assert.Len(t, held, 3)
			assert.False(t, state.Follow(held, before).Moved())
		})
	}
}

// A withdrawn approval stays withdrawn under the text's new key.
func TestRefileCarriesAWithdrawal(t *testing.T) {
	ctx := t.Context()
	a, b := texts("Moor the boat.", "Fortøy båten."), texts("Unload the crates.", "Loss kassene.")
	before := document(a, b)
	w, _ := openWork(t)
	require.NoError(t, w.PutAll(ctx, []state.UnitState{decided(before, 0, "approved"), decided(before, 1, "approved")}))

	after := document(texts("Wear a vest.", "Bruk vest."), a, b)
	held, err := w.Priors(ctx, "d-doc")
	require.NoError(t, err)
	require.NoError(t, w.Refile(ctx, "d-doc", model.Variant("nb"), state.Follow(held, after)))
	require.NoError(t, w.Delete(ctx, state.Key{Scope: "d-doc", Unit: "p#2", Variant: model.Variant("nb")}))

	held, err = w.Priors(ctx, "d-doc")
	require.NoError(t, err)
	require.Len(t, held, 1)
	require.NoError(t, w.Refile(ctx, "d-doc", model.Variant("nb"), state.Follow(held, before)))
	_, ok := w.Get(ctx, state.Key{Scope: "d-doc", Unit: "p#1", Variant: model.Variant("nb")})
	assert.False(t, ok, "the withdrawn approval does not come back with the old name")
	_, ok = w.Get(ctx, state.Key{Scope: "d-doc", Unit: "p#2", Variant: model.Variant("nb")})
	assert.True(t, ok)
}

// ledgers are the two ways a store writes its ledger.
func ledgers(t *testing.T) map[string]*sharedProject {
	t.Helper()
	direct := newSharedProject(t)
	direct.direct = true
	return map[string]*sharedProject{"direct": direct, "journaled": newSharedProject(t)}
}

// refiled files the records of a store on the test document under the names doc
// gives, as every writer of a decision does first.
func refiled(t *testing.T, w *state.WorkStore, doc state.Document) {
	t.Helper()
	held, err := w.Priors(t.Context(), "d-doc")
	require.NoError(t, err)
	require.NoError(t, w.Refile(t.Context(), "d-doc", model.Variant("nb"), state.Follow(held, doc)))
}

// verdicts is what a store answers for each text of the test document.
func verdicts(t *testing.T, w *state.WorkStore, doc state.Document) []string {
	t.Helper()
	held, err := w.Priors(t.Context(), "d-doc")
	require.NoError(t, err)
	byUnit := map[string]state.UnitState{}
	for _, u := range held {
		byUnit[u.Unit] = u
	}
	names := state.Follow(held, doc)
	out := make([]string, len(doc.Units))
	for i, unit := range doc.Units {
		if was, ok := names.Recorded(unit); ok && byUnit[was].Fresh(doc.Read(i)) {
			out[i] = byUnit[was].Decision.ReviewState
		}
	}
	return out
}

// at is u decided again, at another time.
func at(u state.UnitState, verdict, when string) state.UnitState {
	u.Decision.ReviewState, u.Decision.At, u.Updated = verdict, when, when
	u.Status = model.TargetStatusEstablished
	if verdict == "rejected" {
		u.Status = model.TargetStatusDraft
	}
	return u
}

// What replaces a decision reaches the names it was filed under before: a
// checkout that still has the text under its old name, and this one when it
// reads its committed record again.
func TestADecisionIsReplacedUnderEveryName(t *testing.T) {
	moor, unload := texts("Moor the boat.", "Fortøy båten."), texts("Unload the crates.", "Loss kassene.")
	before := document(moor, unload)
	after := document(texts("Wear a vest.", "Bruk vest."), moor, unload)
	key := func(unit string) state.Key {
		return state.Key{Scope: "d-doc", Unit: unit, Variant: model.Variant("nb")}
	}
	tests := []struct {
		name string
		do   func(t *testing.T, w *state.WorkStore, doc state.Document, i int)
		want string
	}{
		{"withdrawn", func(t *testing.T, w *state.WorkStore, doc state.Document, i int) {
			require.NoError(t, w.Delete(t.Context(), key(doc.Units[i])))
		}, ""},
		{"rejected", func(t *testing.T, w *state.WorkStore, doc state.Document, i int) {
			require.NoError(t, w.Put(t.Context(), at(decided(doc, i, "approved"), "rejected", "2026-03-04T10:00:00Z")))
		}, "rejected"},
		{"rejected in a batch", func(t *testing.T, w *state.WorkStore, doc state.Document, i int) {
			require.NoError(t, w.PutAll(t.Context(), []state.UnitState{at(decided(doc, i, "approved"), "rejected", "2026-03-04T10:00:00Z")}))
		}, "rejected"},
	}
	for _, tt := range tests {
		for name, shared := range ledgers(t) {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				ctx := t.Context()
				here, there := shared.checkout("here"), shared.checkout("there")
				approvals := []state.UnitState{decided(before, 0, "approved"), decided(before, 1, "approved")}
				require.NoError(t, here.PutAll(ctx, approvals))
				require.NoError(t, here.Commit(ctx))
				require.NoError(t, there.PutAll(ctx, approvals))

				refiled(t, here, after)
				require.Equal(t, []string{"", "approved", "approved"}, verdicts(t, here, after))
				tt.do(t, here, after, 1)
				assert.Equal(t, []string{"", tt.want, "approved"}, verdicts(t, here, after))
				assert.Equal(t, []string{tt.want, "approved"}, verdicts(t, there, before),
					"the other checkout, where the text below has the name the first text has here")
				assert.Equal(t, []string{"", tt.want, "approved"}, verdicts(t, there, after), "and once it reads the new paragraph")

				// And the other way: what the other checkout decides under the
				// old name reaches the new one.
				require.NoError(t, there.Delete(ctx, key("p#2")))
				assert.Equal(t, []string{"", tt.want, ""}, verdicts(t, here, after))

				// Another document's record arrives with a pull, so this checkout
				// reads the committed lines again, which name the texts as before.
				other := unit("greeting", "d-other", "Hello")
				require.NoError(t, state.WriteCommitted(shared.committed("here"), append(slices.Clone(approvals), other)))
				require.NoError(t, here.Import(ctx))
				assert.Equal(t, []string{"", tt.want, ""}, verdicts(t, here, after), "read in again")

				require.NoError(t, here.Commit(ctx))
				require.NoError(t, there.ClearView(ctx))
				lines, err := state.ReadCommitted(shared.committed("here"))
				require.NoError(t, err)
				require.NoError(t, state.WriteCommitted(shared.committed("there"), lines))
				require.NoError(t, there.Import(ctx))
				assert.Equal(t, []string{"", tt.want, ""}, verdicts(t, there, after), "exported and imported")
			})
		}
	}
}

// The same decision is the same pair, decided by the same person at the same
// time. Another one on an equal pair stands.
func TestADecisionIsReplacedNowhereElse(t *testing.T) {
	ctx := t.Context()
	moor := texts("Moor the boat.", "Fortøy båten.")
	doc := document(moor, moor, moor)
	key := func(unit string) state.Key {
		return state.Key{Scope: "d-doc", Unit: unit, Variant: model.Variant("nb")}
	}
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here, there := shared.checkout("here"), shared.checkout("there")
			byBo := decided(doc, 1, "approved")
			byBo.Decision.By = "bo"
			require.NoError(t, there.PutAll(ctx, []state.UnitState{byBo, at(decided(doc, 2, "approved"), "approved", "2026-03-02T10:00:00Z")}))
			require.NoError(t, here.Put(ctx, decided(doc, 0, "approved")))
			require.NoError(t, here.Delete(ctx, key("p#1")))
			for _, unit := range []string{"p#2", "p#3"} {
				u, ok := there.Get(ctx, key(unit))
				require.True(t, ok, unit)
				assert.Equal(t, "approved", u.Decision.ReviewState)
			}

			// Two equal pairs approved in one moment are two decisions of the
			// checkout that holds them both.
			require.NoError(t, here.PutAll(ctx, []state.UnitState{decided(doc, 0, "approved"), decided(doc, 1, "approved")}))
			require.NoError(t, here.Delete(ctx, key("p#1")))
			_, ok := here.Get(ctx, key("p#2"))
			assert.True(t, ok)
		})
	}
}

// Two equal pairs approved in one moment look like one decision under two keys.
// A checkout that holds neither decides them its own way, in one batch or one
// after the other, and each verdict stays on the text it was made on. A text it
// did not decide never gains an approval, and a later decision there stands.
func TestEqualPairsAreDecidedApart(t *testing.T) {
	ctx := t.Context()
	moor := texts("Moor the boat.", "Fortøy båten.")
	doc := document(moor, moor, moor)
	key := func(unit string) state.Key {
		return state.Key{Scope: "d-doc", Unit: unit, Variant: model.Variant("nb")}
	}
	later := func(i int, verdict string) state.UnitState {
		return at(decided(doc, i, "approved"), verdict, "2026-03-04T10:00:00Z")
	}
	decide := map[string]func(w *state.WorkStore, units ...state.UnitState){
		"in one batch": func(w *state.WorkStore, units ...state.UnitState) { require.NoError(t, w.PutAll(ctx, units)) },
		"one by one": func(w *state.WorkStore, units ...state.UnitState) {
			for _, u := range units {
				require.NoError(t, w.Put(ctx, u))
			}
		},
	}
	for how, put := range decide {
		for _, verdicts := range [][]string{{"approved", "rejected"}, {"rejected", "approved"}} {
			for _, reversed := range []bool{false, true} {
				for name, shared := range ledgers(t) {
					t.Run(fmt.Sprintf("%s/%s first/reversed %v/%s", how, verdicts[0], reversed, name), func(t *testing.T) {
						there, here := shared.checkout("there"), shared.checkout("here")
						require.NoError(t, there.PutAll(ctx, []state.UnitState{decided(doc, 0, "approved"), decided(doc, 1, "approved"), decided(doc, 2, "approved")}))
						units := []state.UnitState{later(0, verdicts[0]), later(1, verdicts[1])}
						if reversed {
							slices.Reverse(units)
						}
						put(here, units...)
						for _, w := range []*state.WorkStore{here, there} {
							for i, verdict := range verdicts {
								u, ok := w.Get(ctx, key(doc.Units[i]))
								require.True(t, ok, doc.Units[i])
								assert.Equal(t, verdict, u.Decision.ReviewState, doc.Units[i])
							}
						}
						u, ok := there.Get(ctx, key("p#3"))
						require.True(t, ok)
						assert.Equal(t, "rejected", u.Decision.ReviewState, "nothing says which of the two p#3 is, so the approval does not win")
					})
				}
			}
		}
	}

	for name, shared := range ledgers(t) {
		t.Run("no approval over a rejection/"+name, func(t *testing.T) {
			there, here := shared.checkout("there"), shared.checkout("here")
			require.NoError(t, there.PutAll(ctx, []state.UnitState{decided(doc, 0, "rejected"), decided(doc, 1, "rejected")}))
			require.NoError(t, here.Put(ctx, later(0, "approved")))
			u, ok := there.Get(ctx, key("p#2"))
			require.True(t, ok)
			assert.Equal(t, "rejected", u.Decision.ReviewState)
		})
	}
	for name, shared := range ledgers(t) {
		t.Run("a later decision stands/"+name, func(t *testing.T) {
			there, here := shared.checkout("there"), shared.checkout("here")
			require.NoError(t, there.PutAll(ctx, []state.UnitState{decided(doc, 0, "approved"), decided(doc, 1, "approved")}))
			require.NoError(t, there.Put(ctx, at(decided(doc, 1, "approved"), "approved", "2026-03-03T10:00:00Z")))
			require.NoError(t, here.Put(ctx, later(0, "rejected")))
			u, ok := there.Get(ctx, key("p#2"))
			require.True(t, ok)
			assert.Equal(t, "approved", u.Decision.ReviewState)
		})
	}
}

// Where two texts and their translations are equal and one of them is deleted,
// records that agree answer for the one that is left. An approval and a
// rejection answer for nothing until a person decides again, and then that
// decision answers, also after an export and an import.
func TestEqualTextsWithDifferentVerdicts(t *testing.T) {
	ctx := t.Context()
	moor, sign := texts("Moor the boat.", "Fortøy båten."), texts("Sign the list.", "Signer listen.")
	both, one := document(sign, moor, moor), document(sign, moor)
	for _, order := range [][]string{{"approved", "rejected"}, {"rejected", "approved"}} {
		for name, shared := range ledgers(t) {
			t.Run(order[0]+" first/"+name, func(t *testing.T) {
				w := shared.checkout("here")
				require.NoError(t, w.PutAll(ctx, []state.UnitState{
					decided(both, 0, "approved"), decided(both, 1, order[0]), decided(both, 2, order[1]),
				}))
				require.Equal(t, []string{"approved", order[0], order[1]}, verdicts(t, w, both))
				below := document(texts("Wear a vest.", "Bruk vest."), sign, moor, moor)
				require.Equal(t, []string{"", "approved", order[0], order[1]}, verdicts(t, w, below), "both are still there")
				require.Equal(t, []string{"approved", ""}, verdicts(t, w, one))

				for i, verdict := range []string{"approved", "rejected"} {
					refiled(t, w, one)
					require.NoError(t, w.Put(ctx, at(decided(one, 1, verdict), verdict, fmt.Sprintf("2026-03-0%dT10:00:00Z", i+4))))
					assert.Equal(t, []string{"approved", verdict}, verdicts(t, w, one))
					require.NoError(t, w.Commit(ctx))

					lines, err := state.ReadCommitted(shared.committed("here"))
					require.NoError(t, err)
					clone := newSharedProject(t).checkout("clone")
					for _, u := range lines {
						require.NoError(t, clone.Put(ctx, u))
					}
					assert.Equal(t, []string{"approved", verdict}, verdicts(t, clone, one))
					refiled(t, clone, one)
					assert.Equal(t, []string{"approved", verdict}, verdicts(t, clone, one))
				}
			})
		}
	}

	// A rejection of an earlier release that names no source.
	bare := decided(both, 2, "rejected")
	bare.Basis, bare.ContentHash = "", ""
	assert.Equal(t, []string{"p#1", "-"}, recordedKeys(state.Follow([]state.UnitState{decided(both, 0, "approved"), decided(both, 1, "approved"), bare}, one), one))

	agree := []state.UnitState{decided(both, 0, "approved"), decided(both, 1, "approved"), decided(both, 2, "approved")}
	assert.Equal(t, []string{"p#1", "p#2"}, recordedKeys(state.Follow(agree, one), one))
}
