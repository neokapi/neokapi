package state_test

import (
	"fmt"
	"slices"
	"strings"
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

// A rejection can name neither the text nor the translation it was made on. It
// holds its text back all the same, so it has to stay with that text when
// another one takes its key: by the text a pull filed it on, and without that by
// the records around it.
func TestFollowARejectionThatNamesNothing(t *testing.T) {
	a, b, c := texts("Moor the boat.", "Fortøy båten."), texts("Unload the crates.", "Loss kassene."), texts("Sign the list.", "Signer listen.")
	before := document(a, b, c)
	filed := decided(before, 1, "rejected")
	filed.Basis, filed.ContentHash, filed.Revision, filed.TargetHash = "", state.SourceHash("Unload the crates."), "", ""
	bare := filed
	bare.ContentHash = ""
	vest, rope := texts("Wear a vest.", "Bruk vest."), texts("Coil the rope.", "Kveil tauet.")

	for name, tc := range map[string]struct {
		records []state.UnitState
		after   []*model.Block
		want    []string
	}{
		"nothing moved": {
			records: []state.UnitState{bare}, after: []*model.Block{a, b, c}, want: []string{"p#1", "p#2", "p#3"},
		},
		"the text it was filed on is known": {
			records: []state.UnitState{filed},
			after:   []*model.Block{vest, a, b, c}, want: []string{"p#1", "-", "p#2", "p#4"},
		},
		"nothing is known": {
			records: []state.UnitState{bare},
			after:   []*model.Block{vest, a, b, c}, want: []string{"p#1", "p#2", "p#3", "p#4"},
		},
		"the records around it": {
			records: []state.UnitState{decided(before, 0, "approved"), bare, decided(before, 2, "approved")},
			after:   []*model.Block{vest, a, b, c}, want: []string{"-", "p#1", "p#2", "p#3"},
		},
		"a text added on both sides": {
			records: []state.UnitState{decided(before, 0, "approved"), filed, decided(before, 2, "approved")},
			after:   []*model.Block{vest, a, rope, b, c}, want: []string{"-", "p#1", "-", "p#2", "p#3"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			after := document(tc.after...)
			assert.Equal(t, tc.want, recordedKeys(state.Follow(tc.records, after), after))
		})
	}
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
			fileUnder(t, w, names)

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
			fileUnder(t, w, names)
			held, err = w.Priors(ctx, "d-doc")
			require.NoError(t, err)
			assert.Len(t, held, 3)
			assert.False(t, state.Follow(held, before).Moved())
		})
	}
}

// Two texts with one source and different translations take each other's keys as
// texts are added above them. Each keeps its own rejection and takes none along
// that is about the other.
func TestRefileLeavesTheNeighborsRejections(t *testing.T) {
	ctx := t.Context()
	first, second := texts("Open", "Åpen"), texts("Open", "Åpne")
	w, _ := openWork(t)
	doc := []*model.Block{first, second}
	require.NoError(t, w.PutAll(ctx, []state.UnitState{decided(document(doc...), 0, "rejected"), decided(document(doc...), 1, "rejected")}))
	for round := range 4 {
		doc = append([]*model.Block{texts(fmt.Sprint("Rule ", round), fmt.Sprint("Regel ", round))}, doc...)
		refiled(t, w, document(doc...))
	}
	records, err := w.Priors(ctx, "d-doc")
	require.NoError(t, err)
	entries, err := w.EntriesInScope(ctx, "d-doc")
	require.NoError(t, err)
	assert.Len(t, entries, 10, "one entry for each text under each key it had")
	history := state.NewTextHistory(records, entries)
	for unit, text := range map[string]*model.Block{"p#5": first, "p#6": second} {
		about := history.InForce(unit)
		require.Len(t, about, 1, unit)
		assert.Equal(t, state.ReadTarget(text, "nb", "en").Revision, about[0].State.Revision)
	}
}

// A rejection that names no source can be about any text that had its key, so it
// stays where it is unless it is the record of the text that moves.
func TestRefileLeavesARejectionOfAnUnknownSource(t *testing.T) {
	ctx := t.Context()
	w, _ := openWork(t)
	title := texts("Harbor", "Havn")
	require.NoError(t, w.PutAll(ctx, []state.UnitState{decided(document(title), 0, "approved")}))
	for _, target := range []string{"Åpne", "Åpen"} {
		u := decided(document(title, texts("Open", target)), 1, "rejected")
		u.Basis, u.ContentHash = "", ""
		require.NoError(t, w.PutAll(ctx, []state.UnitState{u}))
	}
	refiled(t, w, document(texts("Rule", "Regel"), title, texts("Open", "Åpen")))

	entries, err := w.EntriesInScope(ctx, "d-doc")
	require.NoError(t, err)
	moved := slices.DeleteFunc(entries, func(e state.Entry) bool { return e.State.Unit != "p#3" })
	require.Len(t, moved, 1)
	assert.Equal(t, state.ReadTarget(texts("Open", "Åpen"), "nb", "en").Revision, moved[0].State.Revision)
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
	fileUnder(t, w, state.Follow(held, after))
	require.NoError(t, w.Delete(ctx, state.Key{Scope: "d-doc", Unit: "p#2", Variant: model.Variant("nb")}))

	held, err = w.Priors(ctx, "d-doc")
	require.NoError(t, err)
	require.Len(t, held, 1)
	fileUnder(t, w, state.Follow(held, before))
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

// fileUnder files the records of a store on the test document under names.
func fileUnder(t *testing.T, w *state.WorkStore, names state.Names) []state.UnitState {
	t.Helper()
	leftOut, err := w.Refile(t.Context(), "d-doc", model.Variant("nb"), names)
	require.NoError(t, err)
	return leftOut
}

// refiled files the records of a store on the test document under the names doc
// gives, as every writer of a decision does first.
func refiled(t *testing.T, w *state.WorkStore, doc state.Document) {
	t.Helper()
	held, err := w.Priors(t.Context(), "d-doc")
	require.NoError(t, err)
	fileUnder(t, w, state.Follow(held, doc))
}

// verdicts is what a store answers for each text of the test document.
func verdicts(t *testing.T, w *state.WorkStore, doc state.Document) []string {
	t.Helper()
	var out []string
	for _, d := range decisionsOn(t, w, doc) {
		out = append(out, d.ReviewState)
	}
	return out
}

// decisionsOn is the decision a store has on each text of the test document.
func decisionsOn(t *testing.T, w *state.WorkStore, doc state.Document) []state.Decision {
	t.Helper()
	held, err := w.Priors(t.Context(), "d-doc")
	require.NoError(t, err)
	byUnit := map[string]state.UnitState{}
	for _, u := range held {
		byUnit[u.Unit] = u
	}
	names := state.Follow(held, doc)
	out := make([]state.Decision, len(doc.Units))
	for i, unit := range doc.Units {
		if was, ok := names.Recorded(unit); ok && byUnit[was].Fresh(doc.Read(i)) {
			out[i] = byUnit[was].Decision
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
						for i, verdict := range verdicts {
							u, ok := here.Get(ctx, key(doc.Units[i]))
							require.True(t, ok, doc.Units[i])
							assert.Equal(t, verdict, u.Decision.ReviewState, doc.Units[i])
						}

						// Nothing says which of the three texts there is the rejected
						// one. None of them reads as rejected, and an approval that is
						// not given again after the rejection is dropped and named.
						var stand []string
						for _, unit := range doc.Units {
							if u, ok := there.Get(ctx, key(unit)); ok {
								stand = append(stand, unit)
								assert.Equal(t, "approved", u.Decision.ReviewState, unit)
							}
						}
						assert.Subset(t, []string{doc.Units[slices.Index(verdicts, "approved")]}, stand)
						lost, err := there.DropLost(ctx)
						require.NoError(t, err)
						assert.Len(t, lost, 3-len(stand), "each is named")
						for _, l := range lost {
							assert.Equal(t, "approved", l.State.Decision.ReviewState)
							assert.False(t, l.Missing)
						}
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

// written is the record of a run that wrote every text of doc.
func written(doc state.Document) func() []state.UnitState {
	return func() []state.UnitState {
		var out []state.UnitState
		for i, unit := range doc.Units {
			r := doc.Read(i)
			out = append(out, state.UnitState{Unit: unit, Basis: r.Basis, ContentHash: r.ContentHash, Revision: r.Revision})
		}
		return out
	}
}

// Of equal texts one is approved and another rejected. When a text equal to them
// is added, nothing says which of them were decided, and a person decides again.
// The verdicts stay where the document shows that nothing was added before them,
// and in a format whose keys name the texts. So do verdicts that agree.
func TestAnEqualTextIsAdded(t *testing.T) {
	ctx := t.Context()
	moor, sign, call := texts("Moor the boat.", "Fortøy båten."), texts("Sign the list.", "Signer listen."), texts("Call us.", "Ring oss.")
	keyed := func(keys string, blocks ...*model.Block) state.Document {
		doc := document(blocks...)
		doc.Units = strings.Fields(keys)
		return doc
	}
	tests := []struct {
		name          string
		before, after state.Document
		decided, want []string
		// byHand is a translation kapi did not write.
		byHand bool
	}{
		{"alone, rejected first", document(moor, moor), document(moor, moor, moor), []string{"rejected", "approved"}, []string{"", "", ""}, false},
		{"alone, approved first", document(moor, moor), document(moor, moor, moor), []string{"approved", "rejected"}, []string{"", "", ""}, false},
		{"behind a text with a record", document(sign, moor, moor), document(sign, moor, moor, moor), []string{"approved", "rejected", "approved"}, []string{"approved", "", "", ""}, false},
		{"in another part", document(moor, moor, sign, call, moor), document(moor, moor, sign, call, moor, moor), []string{"rejected", "approved", "approved", "approved", "approved"}, []string{"rejected", "approved", "approved", "approved", "approved", ""}, false},
		{"before a text that moved, by hand", document(moor, moor, sign), document(moor, moor, moor, sign), []string{"rejected", "approved", "approved"}, []string{"", "", "", "approved"}, true},
		{"equal verdicts", document(moor, moor), document(moor, moor, moor), []string{"rejected", "rejected"}, []string{"rejected", "rejected", ""}, false},
		{"under a key of its own", keyed("a b", moor, moor), keyed("a c b", moor, moor, moor), []string{"rejected", "approved"}, []string{"rejected", "", "approved"}, false},
		{"under a cell's address", keyed("A1 A2 B1", moor, moor, sign), keyed("A1 A2 A3 B1", moor, moor, moor, sign), []string{"rejected", "approved"}, []string{"", "", "", ""}, false},
		{"one that was there and nobody decided", document(moor, moor, moor), document(moor, moor, moor), []string{"rejected", "approved"}, []string{"rejected", "approved", ""}, false},
		{"one that was there and nobody decided, by hand", document(moor, moor, moor), document(moor, moor, moor), []string{"rejected", "approved"}, []string{"rejected", "approved", ""}, true},
		{"one that was there, below a new paragraph", document(moor, moor, moor), document(call, moor, moor, moor), []string{"rejected", "approved"}, []string{"", "", "", ""}, false},
	}
	for _, tc := range tests {
		for name, shared := range ledgers(t) {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				w := shared.checkout("here")
				if !tc.byHand {
					tc.before.Written, tc.after.Written = written(tc.before), written(tc.before)
				}
				var units []state.UnitState
				for i, verdict := range tc.decided {
					units = append(units, decided(tc.before, i, verdict))
				}
				require.NoError(t, w.PutAll(ctx, units))
				require.Equal(t, tc.decided, verdicts(t, w, tc.before)[:len(tc.decided)])
				assert.Equal(t, tc.want, verdicts(t, w, tc.after))
				refiled(t, w, tc.after)
				if !tc.byHand {
					tc.after.Written = written(tc.after)
				}
				assert.Equal(t, tc.want, verdicts(t, w, tc.after), "after a run")

				last := len(tc.after.Units) - 1
				require.NoError(t, w.Put(ctx, at(decided(tc.after, last, "approved"), "approved", "2026-03-05T10:00:00Z")))
				want := slices.Clone(tc.want)
				want[last] = "approved"
				assert.Equal(t, want, verdicts(t, w, tc.after), "after a new decision")
			})
		}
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

// A reader can put the texts of a document in another order: those of a workbook
// come in the order of the cells that show them. Each keeps its key, and so each
// record keeps its text, where equal texts carry different verdicts too.
func TestFollowTextsInAnotherOrder(t *testing.T) {
	done, moor, crane := texts("Done", "Ferdig"), texts("Moor the boat.", "Fortøy båten."), texts("Crane", "Kran")
	blocks := map[string]*model.Block{"u-a": done, "u-b": moor, "u-c": done, "u-d": crane, "u-e": done}
	in := func(keys ...string) state.Document {
		return state.Document{Units: keys, Read: func(i int) state.Reading { return state.ReadTarget(blocks[keys[i]], "nb", "en") }}
	}
	before := in("u-a", "u-b", "u-c", "u-d", "u-e")
	records := []state.UnitState{
		decided(before, 0, "approved"), decided(before, 1, "approved"), decided(before, 2, "rejected"), decided(before, 3, "rejected"),
	}
	for _, order := range [][]string{
		{"u-c", "u-d", "u-a", "u-e", "u-b"}, {"u-e", "u-d", "u-c", "u-b", "u-a"}, {"u-b", "u-e", "u-c", "u-a", "u-d"},
	} {
		t.Run(strings.Join(order, " "), func(t *testing.T) {
			after := in(order...)
			assert.False(t, state.Follow(records, after).Moved())
			assert.Equal(t, order, recordedKeys(state.Follow(records, after), after))
		})
	}
}
