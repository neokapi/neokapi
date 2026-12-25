package state_test

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// opens is a document with two equal texts, and the same document with a
// paragraph above them. The first of the two then has the key the second had.
func opens() (before, after state.Document) {
	open := texts("Open", "Åpen")
	return document(open, open), document(texts("Welcome", "Velkommen"), open, open)
}

// note notes the equal texts of doc in a checkout, as a filing does, and returns
// what the checkout reads of now with that note.
func note(t *testing.T, w *state.WorkStore, doc, now state.Document) state.Document {
	t.Helper()
	require.NoError(t, w.NoteEqualTexts(t.Context(), "d-doc", model.Variant("nb"), doc))
	texts, err := w.EqualTexts(t.Context(), "d-doc", model.Variant("nb"))
	require.NoError(t, err)
	now.Equal = func() []state.UnitState { return texts }
	return now
}

// given records a verdict on text i of doc in each of the checkouts.
func given(t *testing.T, doc state.Document, i int, verdict, by, when string, checkouts ...*state.WorkStore) {
	t.Helper()
	if verdict == "" {
		return
	}
	u := at(decided(doc, i, verdict), verdict, when)
	u.Decision.By = by
	for _, w := range checkouts {
		require.NoError(t, w.Put(t.Context(), u))
	}
}

// Two checkouts of one project hold the same two equal texts. One has a paragraph
// above them, so its first text has the key that is the second's in the other. A
// decision on either text there answers for that text alone in the other checkout.
func TestADecisionAnswersForNoOtherText(t *testing.T) {
	const first, second, later = "2026-03-01T10:00:00Z", "2026-03-02T10:00:00Z", "2026-03-09T10:00:00Z"
	for _, had := range [][2]string{
		{"approved", "rejected"}, {"rejected", "approved"}, {"", "rejected"}, {"", "approved"},
		{"approved", "approved"}, {"rejected", "rejected"}, {"approved", ""}, {"rejected", ""},
	} {
		for _, times := range []string{"apart", "at once"} {
			for text, words := range []string{"the first", "the second"} {
				for _, again := range []string{"approved", "rejected", "withdrawn"} {
					if again == "withdrawn" && had[text] == "" {
						continue
					}
					for name, shared := range ledgers(t) {
						t.Run(had[0]+"-"+had[1]+" "+times+"/"+words+" "+again+"/"+name, func(t *testing.T) {
							before, after := opens()
							here, there := shared.checkout("here"), shared.checkout("there")
							given(t, before, 0, had[0], "ada", first, here, there)
							if times == "at once" {
								given(t, before, 1, had[1], "ada", first, here, there)
							} else {
								given(t, before, 1, had[1], "bo", second, here, there)
							}
							refiled(t, here, note(t, here, before, after))
							after = note(t, here, after, after)
							require.Equal(t, append([]string{""}, had[:]...), verdicts(t, here, after))

							want := had
							if again == "withdrawn" {
								require.NoError(t, here.Delete(t.Context(), state.Key{Scope: "d-doc", Unit: after.Units[1+text], Variant: model.Variant("nb")}))
								want[text] = ""
							} else {
								given(t, after, 1+text, again, "cy", later, here)
								want[text] = again
							}
							assert.Equal(t, append([]string{""}, want[:]...), verdicts(t, here, after), "in this checkout")
							in := verdicts(t, there, before)
							assert.Equal(t, had[1-text], in[1-text], "the other text in the other checkout")
							assert.Contains(t, []string{had[text], want[text]}, in[text], "this text in the other checkout")

							// The other checkout gets the paragraph too, and later goes
							// back to the snapshot it had.
							require.NoError(t, there.Commit(t.Context()))
							lines, err := state.ReadCommitted(shared.committed("there"))
							require.NoError(t, err)
							refiled(t, there, note(t, there, before, after))
							moved := verdicts(t, there, note(t, there, after, after))
							assert.Equal(t, had[1-text], moved[1+1-text])
							assert.Contains(t, []string{had[text], want[text], ""}, moved[1+text])

							fresh := shared.checkout("fresh")
							require.NoError(t, state.WriteCommitted(shared.committed("fresh"), slices.Clone(lines)))
							require.NoError(t, fresh.Import(t.Context()))
							in = verdicts(t, fresh, before)
							assert.Equal(t, had[1-text], in[1-text], "the other text in a new checkout")
							assert.Contains(t, []string{had[text], want[text]}, in[text], "this text in a new checkout")
						})
					}
				}
			}
		}
	}
}

// In one checkout a paragraph above gives the first of two equal texts the key the
// second has in the other checkout. Each person then decides on a text of their own.
func TestADecisionUnderAKeyTwoTextsShare(t *testing.T) {
	for name, shared := range ledgers(t) {
		t.Run("the same verdict on both/"+name, func(t *testing.T) {
			before, after := opens()
			here, there := shared.checkout("here"), shared.checkout("there")
			note(t, there, before, before)
			given(t, before, 1, "approved", "bo", "2026-03-01T10:00:00Z", there)
			given(t, before, 0, "approved", "ada", "2026-03-02T10:00:00Z", here)
			refiled(t, here, note(t, here, before, after))
			given(t, note(t, here, after, after), 1, "rejected", "ada", "2026-03-03T10:00:00Z", here)
			assert.Equal(t, []string{"", "rejected", ""}, verdicts(t, here, after))
			assert.Equal(t, []string{"", "approved"}, verdicts(t, there, before), "nobody rejected the second text")
		})
	}
	for name, shared := range ledgers(t) {
		t.Run("a decision made in both checkouts/"+name, func(t *testing.T) {
			before, after := opens()
			here, there := shared.checkout("here"), shared.checkout("there")
			given(t, before, 1, "approved", "ada", "2026-03-01T10:00:00Z", there)
			note(t, here, before, before)
			given(t, before, 1, "approved", "bo", "2026-03-02T10:00:00Z", here)
			refiled(t, there, note(t, there, before, after))
			given(t, note(t, there, after, after), 1, "approved", "ada", "2026-03-03T10:00:00Z", there)
			given(t, before, 1, "rejected", "bo", "2026-03-04T10:00:00Z", here)
			assert.Equal(t, []string{"", "rejected"}, verdicts(t, here, before))
			assert.Equal(t, "approved", verdicts(t, there, after)[1], "nobody rejected the first text")
		})
	}
}

// A text that is removed leaves its record behind under its key. When an equal text
// has that key by the next filing, the record says nothing about where that text goes.
func TestARecordOfARemovedTextUnderAnEqualTextsKey(t *testing.T) {
	welcome, open, list := texts("Welcome", "Velkommen"), texts("Open", "Åpen"), texts("Sign the list.", "Signer lista.")
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			w := shared.checkout("here")
			with, without := document(open, open, list, open), document(open, open, open)
			given(t, with, 2, "rejected", "ada", "2026-03-01T10:00:00Z", w)
			fileUnder(t, w, state.Follow(recordsOf(t, w), note(t, w, with, without)))
			noted := note(t, w, without, without)
			given(t, noted, 1, "rejected", "bo", "2026-03-02T10:00:00Z", w)
			now := document(welcome, open, open, open)
			refiled(t, w, note(t, w, without, now))
			assert.Equal(t, []string{"", "", "rejected", ""}, verdicts(t, w, now))
		})
	}
}

// A checkout noted its two equal texts, and somebody approved the second. It then
// pulls from another machine, where a paragraph above gives the first text the key the
// second had, and where the first was rejected. The rejection is on the first text.
func TestAPulledDecisionHasTheKeyOfAnotherText(t *testing.T) {
	sign, open := texts("Sign the list.", "Signer lista."), texts("Open", "Åpen")
	mine, theirs := document(sign, open, open), document(sign, texts("Welcome", "Velkommen"), open, open)
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			there := newSharedProject(t).checkout("there")
			note(t, there, theirs, theirs)
			given(t, theirs, 2, "rejected", "bo", "2026-03-02T10:00:00Z", there)
			require.NoError(t, there.Commit(t.Context()))
			lines := recordsOf(t, there)
			require.Len(t, lines, 1)

			here := shared.checkout("here")
			note(t, here, mine, mine)
			given(t, mine, 2, "approved", "ada", "2026-03-01T10:00:00Z", here)
			require.Equal(t, []string{"", "", "approved"}, verdicts(t, here, mine))
			require.NoError(t, here.Commit(t.Context()))
			require.NoError(t, state.WriteCommitted(shared.committed("here"), lines))
			require.NoError(t, here.Import(t.Context()))

			noted, err := here.EqualTexts(t.Context(), "d-doc", model.Variant("nb"))
			require.NoError(t, err)
			now := theirs
			now.Equal = func() []state.UnitState { return noted }
			assert.Equal(t, []string{"", "", "rejected", ""}, verdicts(t, here, now))
			refiled(t, here, now)
			assert.Equal(t, []string{"", "", "rejected", ""}, verdicts(t, here, note(t, here, theirs, theirs)))
		})
	}
}

// The first text was rejected in one checkout, under the key that the second one has in
// the record of another machine, which approved the second before that. The checkout
// pulls that record and its document. The ledger has a later rejection under the key of
// the approval, and nothing says that it is on another text. Neither answers.
func TestAPulledApprovalUnderTheKeyOfALaterRejection(t *testing.T) {
	sign, open := texts("Sign the list.", "Signer lista."), texts("Open", "Åpen")
	mine, theirs := document(texts("Welcome", "Velkommen"), sign, open, open), document(sign, open, open)
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			there := newSharedProject(t).checkout("there")
			note(t, there, theirs, theirs)
			given(t, theirs, 2, "approved", "bo", "2026-03-01T10:00:00Z", there)
			require.NoError(t, there.Commit(t.Context()))
			lines := recordsOf(t, there)

			pull := func(w *state.WorkStore, checkout string) {
				require.NoError(t, w.Commit(t.Context()))
				require.NoError(t, state.WriteCommitted(shared.committed(checkout), lines))
				require.NoError(t, w.Import(t.Context()))
			}
			other, here := shared.checkout("other"), shared.checkout("here")
			pull(other, "other")
			require.Equal(t, []string{"", "", "approved"}, verdicts(t, other, theirs))

			note(t, here, mine, mine)
			given(t, mine, 2, "rejected", "ada", "2026-03-02T10:00:00Z", here)
			require.Equal(t, []string{"", "", "rejected", ""}, verdicts(t, here, mine))
			pull(here, "here")
			assert.Equal(t, []string{"", "", ""}, verdicts(t, here, theirs))
			lost, err := here.DropLost(t.Context())
			require.NoError(t, err)
			require.Len(t, lost, 1)
			assert.Equal(t, "p#3", lost[0].State.Unit)
			assert.Equal(t, "approved", lost[0].State.Decision.ReviewState)
		})
	}
}

// The first of two texts has lost its decision, because a checkout that never had it
// decided otherwise under its key. A person decides it again before a run has named
// that. The text has the key the second one has elsewhere, which keeps its decision.
func TestATextThatLostItsDecisionIsDecidedAgain(t *testing.T) {
	for _, again := range []string{"approved", "rejected"} {
		for name, shared := range ledgers(t) {
			t.Run(again+"/"+name, func(t *testing.T) {
				before, after := opens()
				here, there := shared.checkout("here"), shared.checkout("there")
				second := map[string]string{"approved": "rejected", "rejected": "approved"}[again]
				given(t, before, 0, "approved", "ada", "2026-03-01T10:00:00Z", here, there)
				given(t, before, 1, second, "bo", "2026-03-02T10:00:00Z", here, there)
				note(t, there, before, before)
				refiled(t, here, note(t, here, before, after))
				after = note(t, here, after, after)
				other := shared.checkout("other")
				note(t, other, before, before)
				given(t, before, 0, "rejected", "bo", "2026-03-03T10:00:00Z", other)
				require.Equal(t, []string{"", "", second}, verdicts(t, here, after))
				require.Equal(t, []string{"", second}, verdicts(t, there, before))

				given(t, after, 1, again, "ada", "2026-03-04T10:00:00Z", here)
				assert.Equal(t, []string{"", again, second}, verdicts(t, here, after))
				assert.Equal(t, second, verdicts(t, there, before)[1])
				assert.Equal(t, "rejected", verdicts(t, other, before)[0])
			})
		}
	}
}

// In one checkout the paragraph above two equal texts comes to say the same as they
// do, and is decided. It goes away again, and the first of the two is decided. The
// other checkout has the two texts all the while, and each shows its own verdict.
func TestAThirdEqualTextComesAndGoes(t *testing.T) {
	opposite := map[string]string{"approved": "rejected", "rejected": "approved"}
	for _, had := range [][2]string{{"approved", "approved"}, {"rejected", "rejected"}, {"approved", "rejected"}, {"rejected", "approved"}, {"approved", ""}, {"rejected", ""}} {
		for name, shared := range ledgers(t) {
			t.Run(had[0]+"-"+had[1]+"/"+name, func(t *testing.T) {
				before, below := opens()
				open := texts("Open", "Åpen")
				three := document(open, open, open)
				here, there := shared.checkout("here"), shared.checkout("there")
				given(t, before, 0, had[0], "ada", "2026-03-01T10:00:00Z", here, there)
				given(t, before, 1, had[1], "bo", "2026-03-02T10:00:00Z", here, there)
				note(t, there, before, before)
				refiled(t, here, note(t, here, before, below))
				refiled(t, here, note(t, here, below, three))

				given(t, note(t, here, three, three), 0, opposite[had[0]], "cy", "2026-03-03T10:00:00Z", here)
				assert.Equal(t, opposite[had[0]], verdicts(t, here, three)[0])
				in := verdicts(t, there, before)
				assert.Contains(t, []string{had[0], ""}, in[0], "nobody decided the first text again")
				assert.Contains(t, []string{had[1], ""}, in[1])

				refiled(t, here, note(t, here, three, before))
				given(t, note(t, here, before, before), 0, opposite[had[0]], "cy", "2026-03-04T10:00:00Z", here)
				assert.Equal(t, opposite[had[0]], verdicts(t, here, before)[0])
				in = verdicts(t, there, before)
				assert.Contains(t, []string{had[1], ""}, in[1], "nobody decided the second text again")
			})
		}
	}
}

// Three texts say the same, and the one that was rejected is written anew. Its record
// stays at the key, where the note of the equal texts has the new text by then. The
// approval of the last one stays on it when a paragraph is added above.
func TestAnEqualTextIsWrittenAnewBeforeTheOthersMove(t *testing.T) {
	stop, open := texts("Stop", "Stopp"), texts("Open", "Åpen")
	for _, translation := range []string{"Åpen", "Åpent"} {
		before := document(texts("Open", translation), open, stop, open)
		anew := document(texts("Close", "Lukk"), open, stop, open)
		above := document(texts("Welcome", "Velkommen"), texts("Close", "Lukk"), open, stop, open)
		for name, shared := range ledgers(t) {
			t.Run(translation+"/"+name, func(t *testing.T) {
				here := shared.checkout("here")
				note(t, here, before, before)
				given(t, before, 0, "rejected", "bo", "2026-03-01T10:00:00Z", here)
				given(t, before, 3, "approved", "bo", "2026-03-01T10:00:00Z", here)
				refiled(t, here, note(t, here, before, anew))
				assert.Equal(t, []string{"", "", "", "approved"}, verdicts(t, here, note(t, here, anew, anew)))
				now := note(t, here, anew, above)
				assert.Equal(t, []string{"", "", "", "", "approved"}, verdicts(t, here, now))
				refiled(t, here, now)
				assert.Equal(t, []string{"", "", "", "", "approved"}, verdicts(t, here, note(t, here, above, above)))
			})
		}
	}
}

// The note of the equal texts can be older than the records, as after a snapshot of
// another version was read in. It then says nothing about the texts, and each decision
// stays on the text with its key.
func TestANoteOfAnotherVersion(t *testing.T) {
	open, shut := texts("Open", "Åpen"), texts("Close", "Lukk")
	other, version := document(shut, open, open, shut), document(open, open, open, texts("Lock", "Lås"))
	another := anotherForm(t, version)
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here := shared.checkout("here")
			given(t, version, 1, "approved", "bo", "2026-03-01T10:00:00Z", here)
			given(t, version, 2, "rejected", "bo", "2026-03-01T10:00:00Z", here)
			given(t, another, 3, "approved", "bo", "2026-03-01T10:00:00Z", here)
			assert.Equal(t, []string{"", "approved", "rejected", "approved"}, verdicts(t, here, note(t, here, other, version)))
		})
	}
}

// anotherForm is doc for a reader that names each source by another of its revisions
// (state.Reading.Bases).
func anotherForm(t *testing.T, doc state.Document) state.Document {
	read := doc.Read
	doc.Read = func(i int) state.Reading {
		r := read(i)
		require.Greater(t, len(r.Bases), 1)
		r.Basis = r.Bases[len(r.Bases)-1]
		return r
	}
	return doc
}

// sourceOnly is doc as the approvals of its source see it (state.ReadSource).
func sourceOnly(doc state.Document) state.Document {
	read := doc.Read
	doc.Read = func(i int) state.Reading {
		r := read(i)
		r.Revision, r.TargetHash = "", ""
		return r
	}
	return doc
}

// A decision can name its source by another revision than the note of the equal texts
// does. It stays with its text all the same when a paragraph is added above, on one of
// the equal texts and on the text before them, for a translation and for a source.
func TestADecisionInAnotherFormThanTheNote(t *testing.T) {
	stop, open := texts("Stop", "Stopp"), texts("Open", "Åpen")
	before := document(stop, open, open, open)
	above := document(texts("Welcome", "Velkommen"), stop, open, open, open)
	for kind, of := range map[string]func(state.Document) state.Document{
		"translation": func(d state.Document) state.Document { return d },
		"source":      sourceOnly,
	} {
		for name, shared := range ledgers(t) {
			for at := range before.Units {
				t.Run(kind+"/"+name+"/"+strconv.Itoa(at), func(t *testing.T) {
					here := shared.checkout("here" + kind + strconv.Itoa(at))
					note(t, here, of(before), of(before))
					given(t, anotherForm(t, of(before)), at, "approved", "bo", "2026-03-01T10:00:00Z", here)
					want := make([]string, len(above.Units))
					want[at+1] = "approved"
					assert.Equal(t, want, verdicts(t, here, note(t, here, of(before), of(above))))
				})
			}
		}
	}
}

// A rejection names its source by another revision than the note does, and its text is
// drafted again. The rejection is about that text still, and not about an equal one that
// has the translation it named.
func TestARejectionInAnotherFormAndANewDraft(t *testing.T) {
	open, anew := texts("Open", "Åpen"), texts("Open", "Lukk opp")
	before, drafted := document(open, open), document(anew, open)
	above := document(texts("Welcome", "Velkommen"), anew, open)
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			here := shared.checkout("here")
			note(t, here, before, before)
			given(t, anotherForm(t, before), 0, "rejected", "bo", "2026-03-01T10:00:00Z", here)
			now := note(t, here, drafted, above)
			held, err := here.Priors(t.Context(), "d-doc")
			require.NoError(t, err)
			names := state.Follow(held, now)
			assert.Empty(t, names.Unsettled())
			unit, ok := names.Recorded("p#2")
			assert.True(t, ok)
			assert.Equal(t, "p#1", unit)
			assert.Equal(t, []string{"", "", ""}, verdicts(t, here, now))
		})
	}
}

// A project of a few checkouts, each with a version of one document of its own,
// where some texts say the same. Every text has an identity that only the test
// knows. Whatever the checkouts do, a text only ever shows a verdict that somebody
// gave to that text with the translation it has, and the one given last in a checkout
// is what it shows there.
// A checkout can withdraw a decision, go back to an earlier version of the document with
// its committed record, and read that record in where the document is the same. A
// decision somebody withdrew never comes back on that machine by any of this, and
// neither does one that it had replaced. One of those can stay in another checkout: an
// approval doesn't reach the names its text had before, so a rejection under such a name
// stays where it is.
// Somebody can decide all the texts that say the same at once. The ledger can't tell these
// decisions apart, so a rejection that is withdrawn on one text can stay in another
// checkout, and in one that pulls from it.
// With two machines each has a ledger of its own, and a checkout can take over the
// document and the committed record of any other one, as a pull does.
func TestDecisionsOverRandomCheckouts(t *testing.T) {
	for _, machines := range []int{1, 2} {
		t.Run(strconv.Itoa(machines), func(t *testing.T) { decisionsOverRandomCheckouts(t, machines) })
	}
}

func decisionsOverRandomCheckouts(t *testing.T, machines int) {
	// A text has an identity and one of its translations.
	type text struct{ id, translation int }
	type version struct {
		texts   []text
		records []state.UnitState
	}
	// A decision on several texts at once has one time, so the text and the time name it
	// here.
	type decision struct {
		text int
		at   string
	}
	type checkout struct {
		*state.WorkStore
		on    *sharedProject
		name  string
		texts []text
		// ended has the rejections that a withdrawn approval had replaced, and the ones
		// that were given to several texts at once and withdrawn on one, which this
		// checkout didn't show any more then.
		ended map[decision]bool
	}
	// The texts with an identity below 3 say the same, and so do their translations.
	document := func(ids []text) state.Document {
		blocks := make([]*model.Block, len(ids))
		for i, of := range ids {
			if blocks[i] = texts("Open", fmt.Sprint("Åpen ", of.translation)); of.id >= 3 {
				blocks[i] = texts(fmt.Sprint("Text ", of.id), fmt.Sprint("Tekst ", of.id, of.translation))
			}
		}
		return document(blocks...)
	}
	shown, lost := 0, 0
	project := func(t *testing.T, seed uint64, name string) {
		shared, other := newSharedProject(t), newSharedProject(t)
		shared.direct, other.direct = name == "direct", name == "direct"
		ctx, r := t.Context(), rand.New(rand.NewPCG(seed, uint64(machines)))
		var steps []string
		step := func(format string, args ...any) { steps = append(steps, fmt.Sprintf(format, args...)) }
		ids := []text{{id: 3}, {id: 0}, {id: 1}, {id: 4}, {id: 2}, {id: 5}}
		next, clock := 6, 0
		given := map[text]map[string]bool{}
		replaced, withdrawn := map[decision]state.Decision{}, map[*sharedProject]map[decision]bool{shared: {}, other: {}}
		made := map[decision]*checkout{} // the checkout each decision was made in
		once := map[string]bool{}        // the times at which several texts were decided
		var versions []version
		checkouts := []*checkout{
			{shared.checkout("a"), shared, "a", slices.Clone(ids), map[decision]bool{}},
			{shared.checkout("b"), shared, "b", slices.Clone(ids), map[decision]bool{}},
		}
		if machines == 2 {
			checkouts = append(checkouts, &checkout{other.checkout("c"), other, "c", slices.Clone(ids), map[decision]bool{}})
		}
		now := func(c *checkout) state.Document {
			doc := document(c.texts)
			noted, err := c.EqualTexts(ctx, "d-doc", model.Variant("nb"))
			require.NoError(t, err)
			doc.Equal = func() []state.UnitState { return noted }
			return doc
		}
		file := func(c *checkout) state.Document {
			doc := now(c)
			held, err := c.Priors(ctx, "d-doc")
			require.NoError(t, err)
			left, err := c.Refile(ctx, "d-doc", model.Variant("nb"), state.Follow(held, doc))
			require.NoError(t, err)
			gone, err := c.DropLost(ctx)
			require.NoError(t, err)
			lost += len(left) + len(gone)
			return note(t, c.WorkStore, doc, doc)
		}
		commit := func(c *checkout) version {
			file(c)
			require.NoError(t, c.Commit(ctx))
			lines, err := state.ReadCommitted(c.on.committed(c.name))
			require.NoError(t, err)
			return version{slices.Clone(c.texts), lines}
		}
		checkOut := func(c *checkout, v version) {
			require.NoError(t, state.WriteCommitted(c.on.committed(c.name), slices.Clone(v.records)))
			require.NoError(t, c.Import(ctx))
			c.texts = slices.Clone(v.texts)
		}
		takeOver := func(c, from *checkout) {
			checkOut(c, commit(from))
			for i, d := range decisionsOn(t, from.WorkStore, now(from)) {
				if once[d.At] {
					delete(c.ended, decision{from.texts[i].id, d.At})
				}
			}
		}
		check := func(c *checkout, doc state.Document) []string {
			got := verdicts(t, c.WorkStore, doc)
			for i, d := range decisionsOn(t, c.WorkStore, doc) {
				id := c.texts[i]
				if got[i] == "" {
					continue
				}
				if shown++; !given[id][got[i]] {
					t.Fatalf("seed %d, %s: text %v of checkout %s shows %q, which nobody gave it\n%s", seed, name, id, c.name, got[i], strings.Join(steps, "\n"))
				}
				if of := (decision{id.id, d.At}); withdrawn[c.on][of] || c.ended[of] {
					t.Fatalf("seed %d, %s: text %v of checkout %s is %s at %s, which was withdrawn\n%s", seed, name, id, c.name, got[i], d.At, strings.Join(steps, "\n"))
				}
			}
			return got
		}
		for range 14 {
			c := checkouts[r.IntN(len(checkouts))]
			switch i := r.IntN(len(c.texts)); r.IntN(11 + machines) {
			case 0, 1:
				c.texts = slices.Insert(c.texts, i, text{id: next})
				step("%s: a text above place %d", c.name, i)
				next++
			case 2:
				if c.texts[i].id >= 3 {
					step("%s: remove text %v", c.name, c.texts[i])
					c.texts = slices.Delete(c.texts, i, i+1)
					continue
				}
				step("%s: text %v is written anew as %d", c.name, c.texts[i], next)
				c.texts[i] = text{id: next}
				next++
			case 3, 4, 5:
				doc := file(c)
				verdict := []string{"approved", "rejected"}[r.IntN(2)]
				clock++
				when, by, had := fmt.Sprintf("2026-03-01T10:%02d:00Z", clock), fmt.Sprint("person ", r.IntN(2)), decisionsOn(t, c.WorkStore, doc)
				// Somebody can decide all the texts that say the same at once.
				alike, all := []int{i}, c.texts[i].id < 3 && r.IntN(3) == 0
				for j, o := range c.texts {
					if all && j != i && o.id < 3 && o.translation == c.texts[i].translation {
						alike = append(alike, j)
						once[when] = true
					}
				}
				var units []state.UnitState
				for _, j := range alike {
					u := at(decided(doc, j, verdict), verdict, when)
					u.Decision.By = by
					units = append(units, u)
					if given[c.texts[j]] == nil {
						given[c.texts[j]] = map[string]bool{}
					}
					given[c.texts[j]][verdict] = true
					of := decision{c.texts[j].id, when}
					replaced[of], made[of] = had[j], c
					step("%s: text %v is %s at %s (%s)", c.name, c.texts[j], verdict, when, doc.Units[j])
				}
				require.NoError(t, c.PutAll(ctx, units))
				got := check(c, note(t, c.WorkStore, doc, doc))
				for _, j := range alike {
					assert.Equal(t, verdict, got[j], "seed %d, %s\n%s", seed, name, strings.Join(steps, "\n"))
				}
			case 6:
				n := &checkout{c.on.checkout(fmt.Sprint("n", len(checkouts))), c.on, fmt.Sprint("n", len(checkouts)), nil, maps.Clone(c.ended)}
				takeOver(n, c)
				// A checkout with another version of the document files once before
				// that changes again. Without that it does not know of the equal
				// texts nobody decided.
				file(n)
				step("%s: a new checkout from %s", n.name, c.name)
				checkouts = append(checkouts, n)
			case 7:
				// kapi writes a translation, and notes the equal texts again.
				file(c)
				c.texts[i].translation = r.IntN(2)
				doc := document(c.texts)
				note(t, c.WorkStore, doc, doc)
				step("%s: text %d is translated again as %d", c.name, c.texts[i].id, c.texts[i].translation)
			case 8:
				doc := file(c)
				d := decisionsOn(t, c.WorkStore, doc)[i]
				if d.At == "" {
					continue
				}
				step("%s: the decision on text %v at %s is withdrawn (%s)", c.name, c.texts[i], d.At, doc.Units[i])
				id := c.texts[i].id
				for before := d; before.At != ""; before = replaced[decision{id, before.At}] {
					if before.ReviewState == "approved" || before.At == d.At && !once[d.At] {
						withdrawn[c.on][decision{id, before.At}] = true
						continue
					}
					for _, o := range checkouts {
						stays := false
						for j, d := range decisionsOn(t, o.WorkStore, now(o)) {
							stays = stays || o.texts[j].id == id && d.At == before.At
						}
						if o.on == c.on && (o == c || !stays) {
							o.ended[decision{id, before.At}] = true
						}
					}
				}
				require.NoError(t, c.Delete(ctx, state.Key{Scope: "d-doc", Unit: doc.Units[i], Variant: model.Variant("nb")}))
				assert.Empty(t, check(c, note(t, c.WorkStore, doc, doc))[i], "seed %d, %s\n%s", seed, name, strings.Join(steps, "\n"))
			case 9:
				versions = append(versions, commit(c))
				step("%s: version %d", c.name, len(versions)-1)
			case 10:
				if len(versions) == 0 {
					continue
				}
				n := r.IntN(len(versions))
				if file(c); slices.Equal(versions[n].texts, c.texts) {
					// `kapi store import` reads it in beside what the checkout has, and
					// after `git pull` it is the record of the checkout. No decision gives
					// way to an older one, except where the replaced record has one on the
					// text, and nobody made a later one here.
					had, whole := decisionsOn(t, c.WorkStore, now(c)), r.IntN(2) == 0
					replacedLines, err := state.ReadCommitted(c.on.committed(c.name))
					if !errors.Is(err, fs.ErrNotExist) {
						require.NoError(t, err)
					}
					stays := func(unit string, i int) bool {
						return !whole || !slices.ContainsFunc(replacedLines, func(u state.UnitState) bool {
							return u.Unit == unit && (u.Decision.At == had[i].At || made[decision{c.texts[i].id, had[i].At}] != c)
						})
					}
					step("%s: reads in the record of version %d, as its own: %t", c.name, n, whole)
					if whole {
						require.NoError(t, state.WriteCommitted(c.on.committed(c.name), slices.Clone(versions[n].records)))
						require.NoError(t, c.Import(ctx))
					} else {
						_, err = c.ReadIn(ctx, slices.Clone(versions[n].records))
						require.NoError(t, err)
					}
					for i, d := range decisionsOn(t, c.WorkStore, now(c)) {
						if d.At < had[i].At && stays(now(c).Units[i], i) {
							t.Fatalf("seed %d, %s: text %v of checkout %s had the decision of %s, and has %q now\n%s", seed, name, c.texts[i], c.name, had[i].At, d.At, strings.Join(steps, "\n"))
						}
					}
					// A record of its own drops the note of the equal texts. A push and a
					// pull read it, and file right after.
					file(c)
					continue
				}
				commit(c)
				step("%s: goes to version %d", c.name, n)
				checkOut(c, versions[n])
				file(c)
			case 11:
				// Somebody types one into the file, which no other text has.
				c.texts[i].translation = next
				step("%s: somebody types translation %d of text %d", c.name, next, c.texts[i].id)
				next++
			case 12:
				if from := checkouts[r.IntN(len(checkouts))]; from != c {
					file(c)
					require.NoError(t, c.Commit(ctx))
					takeOver(c, from)
					step("%s: pulls from %s", c.name, from.name)
					// It shows an approval where the other one has it, or where one
					// made here is later than what the other one has.
					theirs, texts := recordsOf(t, from.WorkStore), document(from.texts)
					for i, verdict := range verdicts(t, c.WorkStore, file(c)) {
						at := func(records []state.UnitState) string {
							for _, u := range records {
								if u.Unit == texts.Units[i] {
									return u.Decision.At + " " + u.Decision.ReviewState
								}
							}
							return ""
						}
						if verdict == "approved" {
							assert.LessOrEqual(t, at(theirs), at(recordsOf(t, c.WorkStore)), "seed %d, %s: text %v\n%s", seed, name, c.texts[i], strings.Join(steps, "\n"))
						}
					}
				}
			}
			for _, c := range checkouts {
				check(c, now(c))
			}
		}
	}
	for seed := range uint64(60) {
		// A subtest gives its files back when it is done.
		for _, name := range []string{"direct", "journaled"} {
			t.Run(fmt.Sprint(seed, "/", name), func(t *testing.T) { project(t, seed, name) })
		}
		if t.Failed() {
			return
		}
	}
	t.Logf("%d verdicts shown, %d dropped", shown, lost)
}
