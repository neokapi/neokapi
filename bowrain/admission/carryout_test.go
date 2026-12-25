package admission_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// ruleWorld is a project whose members answer suggestions on the server.
type ruleWorld struct {
	t    *testing.T
	s    store
	proj admission.Project
}

func onBothStores(t *testing.T, test func(t *testing.T, w ruleWorld)) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			test(t, ruleWorld{t: t, s: s, proj: project(t, s)})
		})
	}
}

// suggest pushes an agent's suggestion of a term rule. An agent notes a word it
// has seen, or writes the rule and leaves it to the gate to have it wait: a
// store sees one of the two.
func (w ruleWorld) suggest(rule profile.TermRule, scope contextop.Scope) string {
	w.t.Helper()
	kind := contextop.KindObserve
	if _, postgres := w.s.(*bstore.PostgresStore); postgres {
		kind = contextop.KindEdit
	}
	seen := ledgerOp(w.t, "ada", kind, map[string]any{
		"actor":   optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"},
		"subject": optypes.Subject{Kind: optypes.SubjectTerm, Term: &rule}, "scope": scope,
	})
	_, err := admit(w.t, w.s, memberOf(w.proj.ID, "ada", manage), w.proj, admission.Batch{Ops: []workspace.Op{seen}, Pushed: true})
	require.NoError(w.t, err)
	return seen.ID
}

func (w ruleWorld) entries() []admission.Entry {
	w.t.Helper()
	entries, err := admission.ReadProjectLog(w.t.Context(), w.s, w.proj.ID, w.proj.Key)
	require.NoError(w.t, err)
	return entries
}

// terms are the ones the project's log has in force.
func (w ruleWorld) terms() []termtypes.Concept {
	w.t.Helper()
	fold, err := projector.FoldTerms(w.t.Context(), gated(w.t, w.s, w.proj).Reader, w.proj.Key, time.Time{}, nil)
	require.NoError(w.t, err)
	return fold.Concepts
}

// answer records a member's answer as a route of the server does: the
// operations of one answer in one segment.
func (w ruleWorld) answer(p principal.Principal, ops ...workspace.Op) contextop.Outcome {
	w.t.Helper()
	latest := ""
	for _, e := range w.entries() {
		latest = max(latest, e.Op.ID)
	}
	for i := range ops {
		ops[i].ID = workspace.NewOpID(ops[i].At, latest)
		latest = ops[i].ID
	}
	data, err := workspace.EncodeSegment(ops)
	require.NoError(w.t, err)
	judged, err := admit(w.t, w.s, p, w.proj, admission.Batch{
		Ops: ops, Objects: []platstore.ContextObject{{Name: workspace.SegmentName("answer"+p.UserID, ops[0].ID), Data: data}}, Answer: true,
	})
	require.NoError(w.t, err)
	require.Len(w.t, judged.Ops, len(ops), "an answer reports what the member did, and no write of the server's")
	return judged.Ops[0].Outcome
}

// words are the terms the project's log has in force, with their standing, and
// where each holds.
func (w ruleWorld) words() []string {
	w.t.Helper()
	out := []string{}
	for _, c := range w.terms() {
		for _, term := range c.Terms {
			word := []string{string(term.Locale), term.Text, string(term.Status)}
			for axis, value := range c.Coordinates() {
				word = append(word, "at "+axis+"="+value)
			}
			out = append(out, strings.Join(word, " "))
		}
	}
	slices.Sort(out)
	return out
}

// termWrites are the terms writes the project's log holds, suggested ones
// included.
func (w ruleWorld) termWrites() []projector.Origin {
	w.t.Helper()
	out := []projector.Origin{}
	for _, e := range w.entries() {
		if e.Op.Kind == projector.KindTerms {
			origin, err := projector.OriginOf(e.Op)
			require.NoError(w.t, err)
			out = append(out, origin)
		}
	}
	return out
}

// Whoever keeps, changes or retires a rule on the server changes the project's
// terms with the same answer, and no write follows an answer that changes none.
func TestAnswer_ChangesTheTermsWithTheRule(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		ben := memberOf(w.proj.ID, "ben", manage)
		avoid := w.suggest(profile.TermRule{Term: "widgetron"}, contextop.Scope{})
		use := w.suggest(profile.TermRule{Term: "utilise", Forms: []string{"utilize"}, Replacement: "use"}, contextop.Scope{})
		require.Empty(t, w.words(), "a suggestion is in no terms")

		w.answer(ben, decision(t, "ben", contextop.KindKeep, avoid))
		assert.Equal(t, []string{"en widgetron forbidden"}, w.words())
		assert.Equal(t, []projector.Origin{{By: admission.Writer, Cause: avoid}}, w.termWrites())

		w.answer(ben, decision(t, "ben", contextop.KindKeep, use))
		assert.Equal(t, []string{"en use preferred", "en utilise forbidden", "en utilize forbidden", "en widgetron forbidden"}, w.words())

		writes := len(w.termWrites())
		w.answer(ben, decision(t, "ben", contextop.KindKeep, use))
		assert.Len(t, w.termWrites(), writes, "keeping a rule that is in force writes nothing")

		w.answer(ben, decision(t, "ben", contextop.KindDrop, use))
		assert.Equal(t, []string{"en use preferred", "en widgetron forbidden"}, w.words(), "a rule that is retired leaves the terms")
		w.answer(ben, decision(t, "ben", contextop.KindDrop, avoid))
		assert.Equal(t, []string{"en use preferred"}, w.words())
	})
}

// A rule that a correction replaces hands its word over: the terms say what the
// member who decided wrote.
func TestAnswer_KeepsACorrectionInPlaceOfTheRule(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		ben := memberOf(w.proj.ID, "ben", manage)
		rule := w.suggest(profile.TermRule{Term: "utilise", Replacement: "use"}, contextop.Scope{})
		w.answer(ben, decision(t, "ben", contextop.KindKeep, rule))

		other := w.suggest(profile.TermRule{Term: "utilise", Replacement: "apply"}, contextop.Scope{})
		assert.Equal(t, []string{"en use preferred", "en utilise forbidden"}, w.words(), "a contested rule stays until somebody decides")
		w.answer(ben, decision(t, "ben", contextop.KindDrop, rule), decision(t, "ben", contextop.KindKeep, other))
		assert.Equal(t, []string{"en apply preferred", "en use preferred", "en utilise forbidden"}, w.words())
		for _, c := range w.terms() {
			if slices.ContainsFunc(c.Terms, func(term termtypes.Term) bool { return term.Text == "utilise" }) {
				assert.True(t, slices.ContainsFunc(c.Terms, func(term termtypes.Term) bool { return term.Text == "apply" }), "the word stands beside what to write now")
			}
		}
	})
}

// An answer and the term it writes stand or fall together: a member who may not
// change the term puts no rule in force, and leaves no write behind.
func TestAnswer_AsksForTheRightToChangeTheTerm(t *testing.T) {
	inAcme := contextop.Scope{Coordinates: map[string]string{"brand": "acme"}}
	limited := func(w ruleWorld) principal.Principal { return limitedTo(acmeOnly, w.proj.ID) }
	tests := []struct {
		name  string
		who   func(w ruleWorld) principal.Principal
		scope contextop.Scope
		want  contextop.Outcome
		words []string
	}{
		{name: "a member who only suggests", who: func(w ruleWorld) principal.Principal {
			return memberOf(w.proj.ID, "cat", platauth.PermViewContent|platauth.PermTranslate)
		}, want: contextop.Suggested},
		{name: "a member of the region", who: limited, scope: inAcme, want: contextop.Admitted,
			words: []string{"en use preferred at brand=acme", "en utilise forbidden at brand=acme"}},
		{name: "a member of the region, and a rule beyond it", who: limited, want: contextop.Suggested},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			onBothStores(t, func(t *testing.T, w ruleWorld) {
				rule := w.suggest(profile.TermRule{Term: "utilise", Replacement: "use"}, tt.scope)
				who := tt.who(w)
				assert.Equal(t, tt.want, w.answer(who, decision(t, who.UserID, contextop.KindKeep, rule)))
				assert.ElementsMatch(t, tt.words, w.words())
				if tt.want == contextop.Suggested {
					assert.Equal(t, optypes.StatusSuggested, statusOf(t, w.s, w.proj, rule))
					assert.Empty(t, w.termWrites(), "no write waits that nobody made")
				}
			})
		})
	}
}

// A checkout sends the terms it wrote with the rule it kept. An approval of both
// writes nothing beside them, in whichever order the log holds them, and an
// approval of the rule alone writes the term.
func TestRelease_WritesTheTermOnce(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		ada := memberOf(w.proj.ID, "ada", manage)
		push := func(ops ...workspace.Op) []string {
			judged, err := admit(t, w.s, ada, w.proj, admission.Batch{Ops: ops, Pushed: true})
			require.NoError(t, err)
			return judged.IDs(contextop.Suggested)
		}
		term := func(rule string, word string) workspace.Op {
			op, err := projector.TermsWrite(w.proj.Key, at, projector.Origin{By: "keep", Cause: rule}, puts(termtypes.Concept{
				ID: "term:en:" + word, Terms: []termtypes.Term{{Text: word, Locale: "en", Status: model.TermForbidden}},
			}))
			return later(t, op, err)
		}
		for _, tt := range []struct {
			name string
			ops  func(rule string) []workspace.Op
		}{
			{"the rule first", func(rule string) []workspace.Op {
				keep := decision(t, "ada", contextop.KindKeep, rule)
				return []workspace.Op{keep, term(rule, "boat")}
			}},
			{"the term first", func(rule string) []workspace.Op {
				write := term(rule, "ship")
				return []workspace.Op{write, decision(t, "ada", contextop.KindKeep, rule)}
			}},
		} {
			word := map[string]string{"the rule first": "boat", "the term first": "ship"}[tt.name]
			rule := w.suggest(profile.TermRule{Term: word}, contextop.Scope{})
			before := len(w.termWrites())
			waits := push(tt.ops(rule)...)
			require.Len(t, waits, 2, tt.name)
			require.NoError(t, release(t, w.s, w.proj, waits, changes(t, w.s, w.proj, waits...)), tt.name)
			assert.Contains(t, w.words(), "en "+word+" forbidden", tt.name)
			assert.Len(t, w.termWrites(), before+1, tt.name)
		}

		rule := w.suggest(profile.TermRule{Term: "raft"}, contextop.Scope{})
		waits := push(decision(t, "ada", contextop.KindKeep, rule))
		shown := changes(t, w.s, w.proj, waits...)
		assert.True(t, slices.ContainsFunc(shown, func(d admission.Difference) bool {
			return d.Key.Kind == admission.RuleTerm && d.Key.Text == "raft"
		}), "the reviewer is shown the term the approval writes")
		require.NoError(t, release(t, w.s, w.proj, waits, shown))
		assert.Contains(t, w.words(), "en raft forbidden")
	})
}

// A term that several projects hold is one record. A rule kept in one of them
// changes the term in the log of each, so a checkout of any of them receives it.
func TestAnswer_ChangesASharedTermInEveryLog(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		w.share("c-use", "use")
		in := ruleWorld{t: t, s: w.s, proj: w.a}
		rule := in.suggest(profile.TermRule{Term: "utilise", Replacement: "use"}, contextop.Scope{})
		in.answer(person(w.a.ID, manage), decision(t, "ada", contextop.KindKeep, rule))
		for _, p := range []admission.Project{w.a, w.b} {
			held := w.shared().Concepts(p.ID)["c-use"]
			require.Len(t, held.Terms, 2, p.Key)
			assert.Equal(t, "utilise", held.Terms[1].Text)
			assert.Equal(t, model.TermForbidden, held.Terms[1].Status)
		}
	})
}

// What a person enters in a checkout arrives as the words and the rule about
// them, and an ordinary word is in force with the push. The approval of the rule
// leaves the word with the status it was entered with. A word that somebody has
// reversed since makes the change another one.
func TestRelease_LeavesTheWordsOfItsPush(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		ada := memberOf(w.proj.ID, "ada", manage)
		word := func(text string, status model.TermStatus) termtypes.Concept {
			return termtypes.Concept{ID: "term:en:" + text, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: status}}}
		}
		enter := func(text string) string {
			write, err := projector.TermsWrite(w.proj.Key, at, projector.Origin{By: "apply"}, puts(word(text, model.TermApproved)))
			write = later(t, write, err)
			rule := ledgerOp(t, "ada", contextop.KindEdit, map[string]any{"subject": optypes.Subject{
				Kind: optypes.SubjectTerm, Term: &profile.TermRule{Replacement: text},
			}})
			judged, err := admit(t, w.s, ada, w.proj, admission.Batch{Ops: []workspace.Op{write, rule}, Pushed: true})
			require.NoError(t, err)
			require.Equal(t, []string{rule.ID}, judged.IDs(contextop.Suggested), "the word is in force and the rule waits")
			return rule.ID
		}

		quay := enter("quay")
		shown := changes(t, w.s, w.proj, quay)
		assert.False(t, slices.ContainsFunc(shown, func(d admission.Difference) bool { return d.Key.Kind == admission.RuleTerm }),
			"the approval writes no term")
		require.NoError(t, release(t, w.s, w.proj, []string{quay}, shown))
		assert.Equal(t, []string{"en quay approved"}, w.words())
		assert.Len(t, w.termWrites(), 1)

		dock := enter("dock")
		shown = changes(t, w.s, w.proj, dock)
		w.wrote(puts(word("dock", model.TermForbidden)))
		stale := release(t, w.s, w.proj, []string{dock}, shown)
		require.ErrorAs(t, stale, new(*admission.Overtaken))
		assert.Contains(t, w.words(), "en dock forbidden")
		require.NoError(t, release(t, w.s, w.proj, []string{dock}, changes(t, w.s, w.proj, dock)))
		assert.NotContains(t, w.words(), "en dock forbidden", "the reviewer decided between the two")
	})
}

// The terms that a push sends beside a rule count as the rule's own only where
// they say the same. Otherwise the approval writes what the rule says, and the
// reviewer is shown that. What somebody wrote after the rule stays, unless it is
// the opposite.
func TestRelease_HoldsTheWordsOfItsPushToTheRule(t *testing.T) {
	word := func(status model.TermStatus) termtypes.Concept {
		return termtypes.Concept{ID: "term:en:quay", Terms: []termtypes.Term{{Text: "quay", Locale: "en", Status: status}}}
	}
	avoid, use := profile.TermRule{Term: "quay"}, profile.TermRule{Replacement: "quay"}
	rival := profile.TermRule{Term: "quay", Competitor: true}
	for _, tt := range []struct {
		name string
		rule profile.TermRule
		// states is the standing that the rule records.
		states model.TermStatus
		// before and after are what the push writes about the word on each side
		// of the rule.
		before, after model.TermStatus
		want          string
		// shown is what the reviewer is shown of the word.
		shown model.TermStatus
	}{
		{name: "a word to avoid, written as approved", rule: avoid, before: model.TermApproved, want: "forbidden", shown: model.TermForbidden},
		{name: "a word to avoid, written as approved after the rule", rule: avoid, before: model.TermForbidden, after: model.TermApproved, want: "forbidden", shown: model.TermForbidden},
		{name: "a rival's name, written as a word to avoid", rule: rival, before: model.TermForbidden, want: "forbidden rival", shown: model.TermForbidden},
		{name: "a word to write, written as one to avoid", rule: use, before: model.TermForbidden, want: "preferred", shown: model.TermPreferred},
		{name: "a preferred word, written as approved", rule: use, states: model.TermPreferred, before: model.TermApproved, want: "preferred", shown: model.TermPreferred},
		{name: "a word to write, with no standing in the rule", rule: use, before: model.TermApproved, want: "approved"},
		{name: "an approved word, preferred after the rule", rule: use, states: model.TermApproved, before: model.TermApproved, after: model.TermPreferred, want: "preferred", shown: model.TermPreferred},
	} {
		t.Run(tt.name, func(t *testing.T) {
			onBothStores(t, func(t *testing.T, w ruleWorld) {
				write := func(status model.TermStatus) workspace.Op {
					op, err := projector.TermsWrite(w.proj.Key, at, projector.Origin{By: "apply"}, puts(word(status)))
					return later(t, op, err)
				}
				subject := optypes.Subject{Kind: optypes.SubjectTerm, Term: &tt.rule}
				if tt.states != "" {
					subject.Entry = &optypes.TermEntry{Status: tt.states}
				}
				ops := []workspace.Op{write(tt.before), ledgerOp(t, "ada", contextop.KindEdit, map[string]any{"subject": subject})}
				if tt.after != "" {
					ops = append(ops, write(tt.after))
				}
				judged, err := admit(t, w.s, memberOf(w.proj.ID, "ada", manage), w.proj, admission.Batch{Ops: ops, Pushed: true})
				require.NoError(t, err)

				waits := judged.IDs(contextop.Suggested)
				require.Contains(t, waits, ops[1].ID)
				shown := changes(t, w.s, w.proj, waits...)
				var status string
				for _, d := range shown {
					if d.Key.Kind == admission.RuleTerm {
						var rules []struct{ Status string }
						require.NoError(t, json.Unmarshal([]byte(d.After), &rules))
						status = rules[0].Status
					}
				}
				assert.Equal(t, string(tt.shown), status)
				require.NoError(t, release(t, w.s, w.proj, waits, shown))
				held := w.terms()
				require.Len(t, held, 1)
				got := string(held[0].Terms[0].Status)
				if held[0].Terms[0].CompetitorTerm {
					got += " rival"
				}
				assert.Equal(t, tt.want, got)
			})
		})
	}
}
