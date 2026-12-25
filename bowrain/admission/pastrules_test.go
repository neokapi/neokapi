package admission_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// recorded stores an answer of the member as a log can hold it from before the
// server wrote the terms with each: in force, and with no write beside it.
func (w ruleWorld) recorded(userID string, op workspace.Op) string {
	w.t.Helper()
	latest := ""
	for _, e := range w.entries() {
		latest = max(latest, e.Op.ID)
	}
	op.ID = workspace.NewOpID(op.At, latest)
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(w.t, err)
	mark, err := admission.JudgementObject([]string{op.ID})
	require.NoError(w.t, err)
	require.NoError(w.t, w.s.InContextTx(w.t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
		return errors.Join(
			tx.PutContextObjects(ctx, w.proj.ID, platstore.Member(userID), []platstore.ContextObject{{Name: workspace.SegmentName("web"+userID, op.ID), Data: data}}),
			tx.PutContextObjects(ctx, w.proj.ID, platstore.ServerPusher(), []platstore.ContextObject{mark}))
	}))
	return op.ID
}

// waits pushes an answer that waits for a review, and returns its id.
func (w ruleWorld) waits(userID string, op workspace.Op) string {
	w.t.Helper()
	judged, err := admit(w.t, w.s, memberOf(w.proj.ID, userID, manage), w.proj, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
	require.NoError(w.t, err)
	require.Equal(w.t, []string{op.ID}, judged.IDs(contextop.Suggested))
	return op.ID
}

// approved stores a member's approval of an operation that waits, as a log can
// hold it from before the server wrote the terms with it.
func (w ruleWorld) approved(userID, id string) {
	w.t.Helper()
	op, err := workspace.GateApproval(w.proj.Key, at, []string{id}, userID)
	w.verdict(op, err)
}

// verdict stores a verdict of the server, with the marks of what it reinstates.
func (w ruleWorld) verdict(op workspace.Op, err error) {
	w.t.Helper()
	require.NoError(w.t, err)
	latest := ""
	for _, e := range w.entries() {
		latest = max(latest, e.Op.ID)
	}
	op.ID = workspace.NewOpID(op.At, latest)
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(w.t, err)
	mark, err := admission.JudgementObject(workspace.VerdictReinstates(op))
	require.NoError(w.t, err)
	require.NoError(w.t, w.s.InContextTx(w.t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
		return tx.PutContextObjects(ctx, w.proj.ID, platstore.ServerPusher(),
			[]platstore.ContextObject{{Name: workspace.SegmentName(admission.Writer, op.ID), Data: data}, mark})
	}))
}

// carryOut runs the pass, with what each member may do today. Whoever is not
// among them has left.
func (w ruleWorld) carryOut(members ...principal.Principal) (admission.PastRules, error) {
	w.t.Helper()
	var did admission.PastRules
	err := w.s.InContextTx(w.t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
		did, err = admission.CarryOutPast(ctx, tx, w.proj, func(_ context.Context, by platstore.Pusher) (principal.Principal, error) {
			i := slices.IndexFunc(members, func(p principal.Principal) bool { return p.UserID == by.UserID })
			if i < 0 {
				return principal.Principal{}, nil
			}
			return members[i], nil
		})
		return err
	})
	return did, err
}

// changesNothing runs the pass once more and holds that it is done.
func (w ruleWorld) changesNothing(members ...principal.Principal) {
	w.t.Helper()
	before := len(w.entries())
	did, err := w.carryOut(members...)
	require.NoError(w.t, err)
	assert.Zero(w.t, did)
	assert.Len(w.t, w.entries(), before, "a second pass writes nothing")
}

func (w ruleWorld) lapsed() []workspace.Lapse {
	w.t.Helper()
	return slices.Collect(maps.Values(admission.LapsedIn(w.entries())))
}

// wrote has ada write concepts of the project's terms.
func (w ruleWorld) wrote(change projector.TermsChange) {
	w.t.Helper()
	over, err := change.Over(concepts(w.terms()))
	require.NoError(w.t, err)
	op, err := projector.TermsWrite(w.proj.Key, at, projector.Origin{By: "test"}, over)
	w.answer(memberOf(w.proj.ID, "ada", manage), later(w.t, op, err))
}

func concepts(list []termtypes.Concept) map[string]termtypes.Concept {
	out := map[string]termtypes.Concept{}
	for _, c := range list {
		out[c.ID] = c
	}
	return out
}

// An answer that changed no term when it was given takes effect with the pass:
// a rule that was kept is in the terms, and one that was retired is out of them.
func TestCarryOutPast_PutsWhatWasAnsweredInForce(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		ben := memberOf(w.proj.ID, "ben", manage)
		avoid := w.suggest(profile.TermRule{Term: "widgetron"}, contextop.Scope{})
		use := w.suggest(profile.TermRule{Term: "utilise", Replacement: "use"}, contextop.Scope{})
		open := w.suggest(profile.TermRule{Term: "gadgetron"}, contextop.Scope{})
		retired := w.suggest(profile.TermRule{Term: "doohickey"}, contextop.Scope{})
		w.answer(ben, decision(t, "ben", contextop.KindKeep, retired))
		require.Equal(t, []string{"en doohickey forbidden"}, w.words())

		w.recorded("ben", decision(t, "ben", contextop.KindKeep, avoid))
		w.recorded("ben", decision(t, "ben", contextop.KindKeep, use))
		w.recorded("ben", decision(t, "ben", contextop.KindDrop, retired))
		require.Equal(t, optypes.StatusEstablished, statusOf(t, w.s, w.proj, avoid))
		require.Equal(t, []string{"en doohickey forbidden"}, w.words(), "the answers changed no term")

		did, err := w.carryOut(ben)
		require.NoError(t, err)
		assert.Equal(t, admission.PastRules{InForce: 2, TakenOut: 1}, did)
		assert.Equal(t, []string{"en use preferred", "en utilise forbidden", "en widgetron forbidden"}, w.words())
		assert.Equal(t, optypes.StatusSuggested, statusOf(t, w.s, w.proj, open), "nobody answered this one")
		assert.Empty(t, w.lapsed())
		for _, e := range w.entries() {
			if origin, _ := projector.OriginOf(e.Op); origin.Cause == avoid {
				assert.Equal(t, platstore.Member("ben"), e.PushedBy, "the term is written as the member who kept the rule")
			}
		}
		w.changesNothing(ben)
	})
}

// What somebody wrote about a word after the answer stands.
func TestCarryOutPast_LeavesWhatWasWrittenSince(t *testing.T) {
	word := func(status model.TermStatus) termtypes.Concept {
		return termtypes.Concept{ID: "c-widgetron", Terms: []termtypes.Term{
			{Text: "gizmo", Locale: "en", Status: model.TermPreferred}, {Text: "widgetron", Locale: "en", Status: status},
		}}
	}
	for _, tt := range []struct {
		name  string
		since func(w ruleWorld)
		want  []string
		did   admission.PastRules
	}{
		{"the word was written and removed again", func(w ruleWorld) {
			w.wrote(puts(word(model.TermForbidden)))
			w.wrote(projector.TermsChange{DeleteConcepts: []string{"c-widgetron"}})
		}, []string{}, admission.PastRules{}},
		{"the word was allowed", func(w ruleWorld) { w.wrote(puts(word(model.TermAdmitted))) },
			[]string{"en gizmo preferred", "en widgetron admitted"}, admission.PastRules{}},
		{"another word was written", func(w ruleWorld) {
			w.wrote(puts(termtypes.Concept{ID: "c-other", Terms: []termtypes.Term{{Text: "gizmo", Locale: "en", Status: model.TermPreferred}}}))
		}, []string{"en gizmo preferred", "en widgetron forbidden"}, admission.PastRules{InForce: 1}},
		{"the word was written in another language", func(w ruleWorld) {
			w.wrote(puts(termtypes.Concept{ID: "c-other", Terms: []termtypes.Term{{Text: "widgetron", Locale: "nb", Status: model.TermPreferred}}}))
		}, []string{"en widgetron forbidden", "nb widgetron preferred"}, admission.PastRules{InForce: 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			onBothStores(t, func(t *testing.T, w ruleWorld) {
				ben := memberOf(w.proj.ID, "ben", manage)
				rule := w.suggest(profile.TermRule{Term: "widgetron"}, contextop.Scope{})
				w.recorded("ben", decision(t, "ben", contextop.KindKeep, rule))
				tt.since(w)
				did, err := w.carryOut(ben)
				require.NoError(t, err)
				assert.Equal(t, tt.did, did)
				assert.Equal(t, tt.want, w.words())
				w.changesNothing(ben)
			})
		})
	}

	t.Run("a concept that had the word, and got another note", func(t *testing.T) {
		onBothStores(t, func(t *testing.T, w ruleWorld) {
			ben := memberOf(w.proj.ID, "ben", manage)
			held := word(model.TermAdmitted)
			w.wrote(puts(held))
			rule := w.suggest(profile.TermRule{Term: "widgetron", Replacement: "gizmo"}, contextop.Scope{})
			w.recorded("ben", decision(t, "ben", contextop.KindKeep, rule))
			held.Definition = "A small part."
			w.wrote(puts(held))
			did, err := w.carryOut(ben)
			require.NoError(t, err)
			assert.Equal(t, admission.PastRules{InForce: 1}, did)
			assert.Equal(t, []string{"en gizmo preferred", "en widgetron forbidden"}, w.words())
			assert.Equal(t, "A small part.", w.terms()[0].Definition)
		})
	})

	t.Run("a rule that was retired, whose word somebody wrote since", func(t *testing.T) {
		onBothStores(t, func(t *testing.T, w ruleWorld) {
			ben := memberOf(w.proj.ID, "ben", manage)
			rule := w.suggest(profile.TermRule{Term: "widgetron"}, contextop.Scope{})
			w.answer(ben, decision(t, "ben", contextop.KindKeep, rule))
			held := w.terms()[0]
			held.Terms = slices.Clone(held.Terms)
			held.Terms[0].Note = "Said the old way."
			w.wrote(puts(held))
			w.recorded("ben", decision(t, "ben", contextop.KindDrop, rule))
			w.changesNothing(ben)
			assert.Equal(t, []string{"en widgetron forbidden"}, w.words())
		})
	})
}

// The pass asks for what the answer would ask for today. Without it the rule is
// a suggestion again, which says who had answered it.
func TestCarryOutPast_AsksForTheRightsOfToday(t *testing.T) {
	inGlobex := contextop.Scope{Coordinates: map[string]string{"brand": "globex"}}
	for _, tt := range []struct {
		name  string
		scope contextop.Scope
		now   func(id string) []principal.Principal
	}{
		{"has left", contextop.Scope{}, func(string) []principal.Principal { return nil }},
		{"manages no terms", contextop.Scope{}, func(id string) []principal.Principal {
			return []principal.Principal{memberOf(id, "ben", manage&^termsOnly)}
		}},
		{"does not review", contextop.Scope{}, func(id string) []principal.Principal { return []principal.Principal{memberOf(id, "ben", termsOnly)} }},
		{"manages another brand", inGlobex, func(id string) []principal.Principal {
			p := limitedTo(acmeOnly, id)
			p.UserID = "ben"
			return []principal.Principal{p}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			onBothStores(t, func(t *testing.T, w ruleWorld) {
				rule := w.suggest(profile.TermRule{Term: "widgetron"}, tt.scope)
				keep := decision(t, "ben", contextop.KindKeep, rule)
				if len(tt.scope.Coordinates) > 0 {
					keep = ledgerOp(t, "ben", contextop.KindKeep, map[string]any{"target": rule, "scope": tt.scope})
				}
				w.recorded("ben", keep)
				did, err := w.carryOut(tt.now(w.proj.ID)...)
				require.NoError(t, err)
				assert.Equal(t, admission.PastRules{Waiting: 1}, did)
				assert.Empty(t, w.words())
				assert.Equal(t, optypes.StatusSuggested, statusOf(t, w.s, w.proj, rule))
				assert.Equal(t, []workspace.Lapse{{By: "ben", Why: workspace.LapseRights}}, w.lapsed())
				w.changesNothing(tt.now(w.proj.ID)...)

				require.Equal(t, contextop.Admitted, w.answer(memberOf(w.proj.ID, "cat", manage), decision(t, "cat", contextop.KindKeep, rule)))
				assert.Len(t, w.words(), 1, "somebody else can keep it")
			})
		})
	}

	t.Run("the reviewer who approved a pushed keep", func(t *testing.T) {
		for _, tt := range []struct {
			name  string
			now   func(id string) []principal.Principal
			want  admission.PastRules
			words []string
			by    []workspace.Lapse
		}{
			{"reviews today", func(id string) []principal.Principal {
				return []principal.Principal{memberOf(id, "ada", termsOnly), memberOf(id, "ben", manage)}
			}, admission.PastRules{InForce: 1}, []string{"en widgetron forbidden"}, nil},
			{"has left", func(id string) []principal.Principal { return []principal.Principal{memberOf(id, "ada", manage)} },
				admission.PastRules{Waiting: 1}, []string{}, []workspace.Lapse{{By: "ben", Why: workspace.LapseRights}}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				onBothStores(t, func(t *testing.T, w ruleWorld) {
					rule := w.suggest(profile.TermRule{Term: "widgetron"}, contextop.Scope{})
					w.approved("ben", w.waits("ada", decision(t, "ada", contextop.KindKeep, rule)))
					require.Equal(t, optypes.StatusEstablished, statusOf(t, w.s, w.proj, rule))
					require.Empty(t, w.words(), "the approval changed no term")

					did, err := w.carryOut(tt.now(w.proj.ID)...)
					require.NoError(t, err)
					assert.Equal(t, tt.want, did)
					assert.Equal(t, tt.words, w.words())
					assert.Equal(t, tt.by, w.lapsed())
					for _, e := range w.entries() {
						if e.Op.Kind == projector.KindTerms {
							assert.Equal(t, platstore.Member("ben"), e.PushedBy, "the term is written as the member who approved the rule")
						}
					}
					w.changesNothing(tt.now(w.proj.ID)...)
				})
			})
		}
	})

	t.Run("a word that somebody wrote while the keep waited", func(t *testing.T) {
		onBothStores(t, func(t *testing.T, w ruleWorld) {
			rule := w.suggest(profile.TermRule{Term: "widgetron", Replacement: "gizmo"}, contextop.Scope{})
			waits := w.waits("ada", decision(t, "ada", contextop.KindKeep, rule))
			w.wrote(puts(termtypes.Concept{ID: "c-widgetron", Terms: []termtypes.Term{{Text: "widgetron", Locale: "en", Status: model.TermAdmitted}}}))
			w.approved("ben", waits)
			did, err := w.carryOut(memberOf(w.proj.ID, "ben", manage))
			require.NoError(t, err)
			assert.Equal(t, admission.PastRules{InForce: 1}, did, "the approval came last")
			assert.Equal(t, []string{"en gizmo preferred", "en widgetron forbidden"}, w.words())
		})
	})

	t.Run("a member who sent somebody's keep again", func(t *testing.T) {
		onBothStores(t, func(t *testing.T, w ruleWorld) {
			rule := w.suggest(profile.TermRule{Term: "widgetron"}, contextop.Scope{})
			keep := w.waits("ada", decision(t, "ada", contextop.KindKeep, rule))
			verdict, err := workspace.GateVerdictBy(w.proj.Key, at, nil, []string{keep}, "ben")
			w.verdict(verdict, err)
			did, err := w.carryOut(memberOf(w.proj.ID, "ben", manage))
			require.NoError(t, err)
			assert.Equal(t, admission.PastRules{InForce: 1}, did)
		})
	})

	t.Run("an earlier member who kept it too", func(t *testing.T) {
		onBothStores(t, func(t *testing.T, w ruleWorld) {
			rule := w.suggest(profile.TermRule{Term: "widgetron"}, contextop.Scope{})
			w.recorded("cat", decision(t, "cat", contextop.KindKeep, rule))
			w.recorded("ben", decision(t, "ben", contextop.KindKeep, rule))
			did, err := w.carryOut(memberOf(w.proj.ID, "cat", manage))
			require.NoError(t, err)
			assert.Equal(t, admission.PastRules{InForce: 1}, did)
			assert.Equal(t, []string{"en widgetron forbidden"}, w.words())
		})
	})

	t.Run("a term that another project holds", func(t *testing.T) {
		for there, want := range map[string]admission.PastRules{"reviews there": {InForce: 1}, "does not review there": {Waiting: 1}} {
			t.Run(there, func(t *testing.T) {
				bothStores(t, func(t *testing.T, w *twoProjects) {
					w.share("c-use", "use")
					in := ruleWorld{t: t, s: w.s, proj: w.a}
					ben := memberOf(w.a.ID, "ben", manage)
					ben.Elsewhere = map[string]principal.Standing{w.b.ID: {Permissions: manage}}
					if want.Waiting > 0 {
						ben.Elsewhere[w.b.ID] = principal.Standing{Permissions: manage &^ admission.ReviewPermission}
					}
					rule := in.suggest(profile.TermRule{Term: "utilise", Replacement: "use"}, contextop.Scope{})
					in.recorded("ben", decision(t, "ben", contextop.KindKeep, rule))
					did, err := in.carryOut(ben)
					require.NoError(t, err)
					assert.Equal(t, want, did)
					for _, p := range []admission.Project{w.a, w.b} {
						assert.Len(t, w.shared().Concepts(p.ID)["c-use"].Terms, 1+want.InForce, "the rule stands in both projects or in neither")
					}
				})
			})
		}
	})
}

// A rule the terms cannot hold, or say the opposite of, waits by itself.
func TestCarryOutPast_OneRuleHoldsUpNoOther(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		ben := memberOf(w.proj.ID, "ben", manage)
		w.wrote(puts(termtypes.Concept{ID: "c-kapi", Terms: []termtypes.Term{{Text: "kapi", Locale: "en", Status: model.TermPreferred}}}))
		var rules []string
		for _, word := range []string{"first", "kapi", "far", "last"} {
			rules = append(rules, w.suggest(profile.TermRule{Term: word}, contextop.Scope{}))
		}
		far, ended := time.Date(9999, 6, 1, 0, 0, 0, 0, time.UTC), time.Now().Add(-time.Hour)
		old := w.suggest(profile.TermRule{Term: "over"}, contextop.Scope{})
		w.recorded("ben", decision(t, "ben", contextop.KindKeep, rules[0]))
		w.recorded("ben", decision(t, "ben", contextop.KindKeep, rules[1]))
		w.recorded("ben", ledgerOp(t, "ben", contextop.KindKeep, map[string]any{"target": rules[2], "scope": contextop.Scope{ValidTo: &far}}))
		w.recorded("ben", decision(t, "ben", contextop.KindKeep, rules[3]))
		w.recorded("ben", ledgerOp(t, "ben", contextop.KindKeep, map[string]any{"target": old, "scope": contextop.Scope{ValidTo: &ended}}))

		did, err := w.carryOut(ben)
		require.NoError(t, err)
		assert.Equal(t, admission.PastRules{InForce: 2, Waiting: 2}, did)
		assert.Equal(t, []string{"en first forbidden", "en kapi preferred", "en last forbidden"}, w.words())
		assert.ElementsMatch(t, []workspace.Lapse{{By: "ben", Why: workspace.LapseTerms}, {By: "ben", Why: workspace.LapseDates}}, w.lapsed())
		w.changesNothing(ben)
	})
}

// A right that could not be read is no answer: the project stays as it was, for
// the next run.
func TestCarryOutPast_AFailedReadChangesNothing(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		rule := w.suggest(profile.TermRule{Term: "widgetron"}, contextop.Scope{})
		w.recorded("ben", decision(t, "ben", contextop.KindKeep, rule))
		before, down := len(w.entries()), errors.New("the database is down")
		err := w.s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
			_, err := admission.CarryOutPast(ctx, tx, w.proj, func(context.Context, platstore.Pusher) (principal.Principal, error) {
				return principal.Principal{}, down
			})
			return err
		})
		require.ErrorIs(t, err, down)
		assert.Len(t, w.entries(), before)
		assert.Equal(t, optypes.StatusEstablished, statusOf(t, w.s, w.proj, rule))
	})
}
