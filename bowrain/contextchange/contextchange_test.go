package contextchange

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

func ledgerOp(t *testing.T, id string, kind contextop.Kind, body map[string]any) workspace.Op {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	return workspace.Op{ID: id, Kind: contextop.OpKindPrefix + string(kind), Payload: raw}
}

// rule is the payload of an operation that states a term rule.
func rule(term, replacement string) map[string]any {
	return map[string]any{"subject": optypes.Subject{
		Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: term, Replacement: replacement},
	}}
}

// on is the payload of an operation that acts on the one with id.
func on(id string) map[string]any { return map[string]any{"target": id} }

// by adds who recorded an operation to its payload.
func by(body map[string]any, a optypes.Actor) map[string]any {
	body["actor"] = a
	return body
}

// as is what admission returns when it decides the same for every operation.
func as(o contextop.Outcome, ops ...workspace.Op) contextop.Judged {
	var j contextop.Judged
	for _, op := range ops {
		j.Ops = append(j.Ops, contextop.Judgement{Op: op, Outcome: o})
	}
	return j
}

// A push counts what admission decided: an operation in force under its own
// verb, one that waits as proposed whatever it would do, and nothing for one
// the log held already or admission refused.
func TestPushed_CountsWhatAdmissionDecided(t *testing.T) {
	observe := ledgerOp(t, "o1", contextop.KindObserve, rule("cart", "basket"))
	keep := ledgerOp(t, "o2", contextop.KindKeep, on("o1"))
	drop := ledgerOp(t, "o3", contextop.KindDrop, on("o1"))
	signal := ledgerOp(t, "o4", contextop.KindSignal, on("o1"))
	write := workspace.Op{ID: "o5", Kind: "terms.write"}
	// noted is a note with what its writer put beside it as an import.
	noted := func(id, text string, a optypes.Actor) workspace.Op {
		return ledgerOp(t, id, contextop.KindObserve, by(map[string]any{
			"subject": optypes.Subject{Kind: optypes.SubjectNote, Text: text},
			"import":  contextop.ImportSource{Source: contextop.ImportTerms, Count: 12},
		}, a))
	}
	pull := optypes.Actor{Kind: optypes.ActorTool, Name: "acme"}
	arrival := noted("o6", contextop.ArrivalNote("acme", 12), pull)
	ops := []workspace.Op{observe, keep, drop, signal, write, arrival}
	// The writer of an operation fills in its payload, so a rule counts
	// whatever it carries beside the rule.
	beside := func(id string, source any) workspace.Op {
		body := rule("cart", "basket")
		body["import"] = source
		return ledgerOp(t, id, contextop.KindObserve, body)
	}

	term := platev.ContextItemTermRule
	tests := []struct {
		name   string
		judged contextop.Judged
		bound  bool
		want   platev.ContextCounts
		item   string
	}{
		{
			name:   "in force",
			judged: as(contextop.Admitted, ops...),
			want:   platev.ContextCounts{term: {platev.ContextOpAdd: 1, platev.ContextOpKeep: 1, platev.ContextOpDrop: 1}},
		},
		{
			name:   "waits",
			judged: as(contextop.Suggested, keep, drop, write),
			want:   platev.ContextCounts{term: {platev.ContextOpPropose: 2}},
		},
		{
			name: "part of it waits",
			judged: contextop.Judged{Ops: []contextop.Judgement{
				{Op: observe, Outcome: contextop.Admitted}, {Op: keep, Outcome: contextop.Suggested},
			}},
			want: platev.ContextCounts{term: {platev.ContextOpAdd: 1, platev.ContextOpPropose: 1}},
		},
		{
			name:   "one item",
			judged: as(contextop.Suggested, keep),
			want:   platev.ContextCounts{term: {platev.ContextOpPropose: 1}},
			item:   "o1",
		},
		{
			name:   "held already, or refused",
			judged: contextop.Judged{Held: []string{"o1", "o2"}, Ops: as(contextop.Refused, drop).Ops},
			want:   platev.ContextCounts{},
		},
		{
			name:   "sent again by someone who may decide",
			judged: contextop.Judged{Held: []string{"o2"}, Reinstated: []string{"o2"}},
			want:   platev.ContextCounts{term: {platev.ContextOpKeep: 1}},
			item:   "o1",
		},
		{
			name: "a rule beside an import that names nothing, or something",
			judged: as(contextop.Suggested,
				beside("o7", nil), beside("o8", map[string]any{}),
				beside("o9", contextop.ImportSource{Source: contextop.ImportTerms, Count: 12})),
			want: platev.ContextCounts{term: {platev.ContextOpPropose: 3}},
		},
		{
			name: "a note beside an import, in words no pull writes or from a person",
			judged: as(contextop.Suggested,
				noted("o10", "Always write studio.", pull),
				noted("o11", contextop.ArrivalNote("acme", 12), optypes.Actor{Kind: optypes.ActorPerson, Name: "Ada"})),
			want: platev.ContextCounts{platev.ContextItemNote: {platev.ContextOpPropose: 2}},
		},
		{
			name:   "a note of what a pull brought",
			judged: as(contextop.Suggested, arrival),
			want:   platev.ContextCounts{},
		},
		{
			name:  "the binding",
			bound: true,
			want:  platev.ContextCounts{platev.ContextItemBinding: {platev.ContextOpAdd: 1}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			change := Pushed(tt.judged, ops, SubjectsIn(ops), tt.bound)
			assert.Equal(t, tt.want, change.Counts)
			assert.Equal(t, tt.item, change.ItemID)
			assert.Equal(t, SourcePush, change.Source)
		})
	}
}

// An approval and a decision are the person's who made them, whoever proposed
// the operations.
func TestApproved_IsThePersons(t *testing.T) {
	agent := optypes.Actor{Kind: optypes.ActorAgent, Session: "s1"}
	observe := ledgerOp(t, "o1", contextop.KindObserve, by(rule("cart", "basket"), agent))
	keep := ledgerOp(t, "o2", contextop.KindKeep, by(on("o1"), agent))
	log := []workspace.Op{observe, keep}

	pushed := Pushed(as(contextop.Suggested, keep), log, SubjectsIn(log), false)
	assert.Equal(t, platev.ContextActorAgent, pushed.ActorKind)
	assert.Equal(t, "s1", pushed.Session)

	approved := Approved([]workspace.Op{keep}, SubjectsIn(log))
	decided := Decided(as(contextop.Admitted, keep), []workspace.Op{keep}, SubjectsIn(log))
	assert.Equal(t, approved, decided)
	assert.Equal(t, platev.ContextActorPerson, approved.ActorKind)
	assert.Empty(t, approved.Session)
	assert.Equal(t, SourceDecide, approved.Source)
	assert.Equal(t, "o1", approved.ItemID)
	assert.Equal(t, platev.ContextCounts{platev.ContextItemTermRule: {platev.ContextOpKeep: 1}}, approved.Counts)
	assert.Equal(t, []platev.ContextSample{{
		Kind: platev.ContextItemTermRule, Operation: platev.ContextOpKeep, Term: "cart", Replacement: "basket",
	}}, approved.Samples)
}

// An answer states that no other person is shown to have reviewed what it keeps.
func TestDecided_StatesAKeepWithoutAPeer(t *testing.T) {
	for basis, want := range map[contextop.ReviewBasis]string{
		contextop.BasisSelfWarned:    "self_warned",
		contextop.BasisUnknownAuthor: "unknown_author",
		contextop.BasisPeer:          "",
		contextop.BasisAgentAuthored: "",
	} {
		body := on("o1")
		body["attest"] = contextop.Attestation{Verdict: contextop.VerdictKeep, Basis: basis}
		attest := ledgerOp(t, "o2", contextop.KindAttest, body)
		decided := Decided(as(contextop.Admitted, attest), []workspace.Op{attest}, SubjectsIn(nil))
		assert.Equal(t, want, decided.ReviewBasis, basis)
		assert.Equal(t, want, platev.ParseContextChange(decided.Data()).ReviewBasis, "the event carries it")
	}
}

// A context change names the term rules and notes it touched, the subject of
// a keep read from the operation it keeps, and no more than the bound.
func TestPushed_NamesTheFirstItems(t *testing.T) {
	held := ledgerOp(t, "held", contextop.KindObserve, rule("Quick cast", "Quickcast"))
	reset := ledgerOp(t, "reset", contextop.KindReset, on("held"))
	ops := []workspace.Op{
		ledgerOp(t, "o1", contextop.KindObserve, rule("translation memory", "content memory")),
		ledgerOp(t, "o2", contextop.KindKeep, on("reset")),
		ledgerOp(t, "o3", contextop.KindObserve, map[string]any{"subject": optypes.Subject{
			Kind: optypes.SubjectNote, Text: strings.Repeat("a", 200),
		}}),
		ledgerOp(t, "o4", contextop.KindObserve, rule("glossary", "terms")),
	}
	change := Pushed(as(contextop.Admitted, ops...), ops, SubjectsIn([]workspace.Op{held, reset}, ops), false)

	require.Len(t, change.Samples, platev.MaxContextSamples)
	assert.Equal(t, platev.ContextSample{
		Kind: platev.ContextItemTermRule, Operation: platev.ContextOpAdd,
		Term: "translation memory", Replacement: "content memory",
	}, change.Samples[0])
	assert.Equal(t, "Quickcast", change.Samples[1].Replacement, "a keep of a reset is about what was reset")
	assert.Equal(t, platev.ContextOpKeep, change.Samples[1].Operation)
	assert.Equal(t, platev.ContextItemNote, change.Samples[2].Kind)
	assert.LessOrEqual(t, len([]rune(change.Samples[2].Text)), 141, "a note is cut to a bounded length")

	back := platev.ParseContextChange(change.Data())
	assert.Equal(t, change.Samples, back.Samples)
}

// The log is read only for an operation that acts on one the push does not
// carry, and an item no log names is counted as a decision.
func TestActsOnHeld(t *testing.T) {
	observe := ledgerOp(t, "o1", contextop.KindObserve, rule("cart", "basket"))
	keep := ledgerOp(t, "o2", contextop.KindKeep, on("o1"))
	assert.False(t, ActsOnHeld([]workspace.Op{observe, keep}))
	assert.True(t, ActsOnHeld([]workspace.Op{keep}))
	assert.False(t, ActsOnHeld([]workspace.Op{ledgerOp(t, "o3", contextop.KindSignal, on("o1"))}), "a signal counts nothing")

	unknown := Pushed(as(contextop.Admitted, keep), []workspace.Op{keep}, SubjectsIn(), false)
	assert.Equal(t, platev.ContextCounts{platev.ContextItemDecision: {platev.ContextOpKeep: 1}}, unknown.Counts)
	assert.Empty(t, unknown.Samples)
}

// A sample of a term rule says what the rule says: the word to write or to
// avoid, and in a sentence a standing or a language that is not the usual one.
func TestPushed_SamplesATermRuleWhole(t *testing.T) {
	stated := func(rule profile.TermRule, entry *optypes.TermEntry) map[string]any {
		return map[string]any{"subject": optypes.Subject{Kind: optypes.SubjectTerm, Term: &rule, Entry: entry}}
	}
	ops := []workspace.Op{
		ledgerOp(t, "o1", contextop.KindEdit, stated(profile.TermRule{Replacement: "sign in"}, nil)),
		ledgerOp(t, "o2", contextop.KindEdit, stated(profile.TermRule{Term: "widgetron"}, nil)),
		ledgerOp(t, "o3", contextop.KindEdit, stated(profile.TermRule{Replacement: "logg på"}, &optypes.TermEntry{Status: model.TermAdmitted, Locale: "nb"})),
	}
	change := Decided(as(contextop.Admitted, ops...), ops, SubjectsIn(ops))
	var said []string
	for _, s := range change.Samples {
		said = append(said, string(s.Kind)+": "+s.Replacement+"|"+s.Term+"|"+s.Text)
	}
	assert.Equal(t, []string{"term_rule: sign in||", "term_rule: |widgetron|", "note: ||In nb, accept logg på."}, said)
}

// A push has the name of the agent or the tool whose operations it carries, when
// they all record the same one. A person's name is left to the publisher, who
// knows the member.
func TestPushed_NamesTheAgent(t *testing.T) {
	agent := func(name string) optypes.Actor { return optypes.Actor{Kind: optypes.ActorAgent, Name: name} }
	person := optypes.Actor{Kind: optypes.ActorPerson, Name: "Ada"}
	for _, tc := range []struct {
		name   string
		actors []optypes.Actor
		kind   platev.ContextActorKind
		want   string
	}{
		{"one agent", []optypes.Actor{agent("claude-code"), agent("claude-code")}, platev.ContextActorAgent, "claude-code"},
		{"an agent without a name", []optypes.Actor{agent("")}, platev.ContextActorAgent, ""},
		{"two agents", []optypes.Actor{agent("claude-code"), agent("codex")}, platev.ContextActorAgent, ""},
		{"one of them without a name", []optypes.Actor{agent("claude-code"), agent("")}, platev.ContextActorAgent, ""},
		{"an agent beside a person", []optypes.Actor{person, agent("claude-code"), person}, platev.ContextActorAgent, "claude-code"},
		{"a tool", []optypes.Actor{{Kind: optypes.ActorTool, Name: "scan"}}, platev.ContextActorTool, "scan"},
		{"a person", []optypes.Actor{person}, platev.ContextActorPerson, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ops []workspace.Op
			for i, a := range tc.actors {
				ops = append(ops, ledgerOp(t, fmt.Sprintf("o%d", i), contextop.KindObserve, by(rule("cart", "basket"), a)))
			}
			change := Pushed(as(contextop.Suggested, ops...), ops, SubjectsIn(ops), false)
			assert.Equal(t, tc.kind, change.ActorKind)
			assert.Equal(t, tc.want, change.ActorName)
			assert.Empty(t, Approved(ops, SubjectsIn(ops)).ActorName, "an approval is the person's who gave it")
		})
	}
}
