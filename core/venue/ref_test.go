package venue

import (
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/ref"
)

func decision(unit, variant, status string) UnitDecision {
	return UnitDecision{
		ItemName: "docs/intro.md", Unit: unit, Variant: variant,
		Status: status, ReviewState: "approved", DecidedBy: "ana", Updated: "2026-08-01T00:00:00Z",
	}
}

func TestDecisionsComponentIsOrderIndependent(t *testing.T) {
	a := DecisionsComponent([]UnitDecision{
		decision("u1", "nb", "established"),
		decision("u2", "fr", "translated"),
	})
	b := DecisionsComponent([]UnitDecision{
		decision("u2", "fr", "translated"),
		decision("u1", "nb", "established"),
	})
	assert.Equal(t, a, b,
		"the committed record arrives in shard order and the ledger in SQL order; they must still agree")
	assert.NotEmpty(t, a)
}

func TestDecisionsComponentMovesOnlyOnADecision(t *testing.T) {
	base := []UnitDecision{decision("u1", "nb", "established")}
	component := DecisionsComponent(base)

	tests := []struct {
		name   string
		mutate func(UnitDecision) UnitDecision
		moves  bool
	}{
		{name: "an unchanged replay", mutate: func(d UnitDecision) UnitDecision { return d }},
		{
			name:   "a bumped record time alone",
			mutate: func(d UnitDecision) UnitDecision { d.Updated = "2099-01-01T00:00:00Z"; return d },
		},
		{
			name:   "a changed rung",
			mutate: func(d UnitDecision) UnitDecision { d.Status = "draft"; return d },
			moves:  true,
		},
		{
			name:   "a changed review verdict",
			mutate: func(d UnitDecision) UnitDecision { d.ReviewState = "rejected"; return d },
			moves:  true,
		},
		{
			name:   "a different decider",
			mutate: func(d UnitDecision) UnitDecision { d.DecidedBy = "ben"; return d },
			moves:  true,
		},
		{
			name:   "a parked unit",
			mutate: func(d UnitDecision) UnitDecision { d.Parked = true; return d },
			moves:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next := []UnitDecision{tt.mutate(base[0])}
			got := DecisionsComponent(next)
			if tt.moves {
				assert.NotEqual(t, component, got)
				assert.False(t, SameDecision(base[0], next[0]))
				return
			}
			assert.Equal(t, component, got)
			assert.True(t, SameDecision(base[0], next[0]),
				"a record the store would skip as unchanged must not move the component")
		})
	}
}

// TestDecisionIdentityAgreesWithSameDecision is the invariant the store depends
// on: what counts as a change and what moves the component are one definition.
func TestDecisionIdentityAgreesWithSameDecision(t *testing.T) {
	a := decision("u1", "nb", "established")
	b := a
	b.Updated = "2099-01-01T00:00:00Z"
	c := a
	c.Note = "reworded"

	assert.True(t, SameDecision(a, b))
	assert.Equal(t, DecisionIdentity(a), DecisionIdentity(b))
	assert.False(t, SameDecision(a, c))
	assert.NotEqual(t, DecisionIdentity(a), DecisionIdentity(c))
}

func TestDecisionsComponentIgnoresUnkeyedRecords(t *testing.T) {
	assert.Empty(t, DecisionsComponent(nil))
	assert.Empty(t, DecisionsComponent([]UnitDecision{{ItemName: "x"}}),
		"a record with no unit or variant keys nothing and must not fabricate a component")
}

func concept(id, definition string, termTexts ...string) termtypes.Concept {
	c := termtypes.Concept{ID: id, Domain: "product", Definition: definition}
	for _, text := range termTexts {
		c.Terms = append(c.Terms, termtypes.Term{
			Text: text, Locale: model.LocaleEnglish, Status: model.TermPreferred,
		})
	}
	return c
}

func TestTermsComponent(t *testing.T) {
	base := []termtypes.Concept{concept("c1", "The loop.", "convergence"), concept("c2", "A voice.", "voice")}
	relations := []termtypes.ConceptRelation{{ID: "r1", SourceID: "c1", TargetID: "c2", RelationType: "RELATED"}}
	component := TermsComponent(base, relations)

	tests := []struct {
		name      string
		concepts  []termtypes.Concept
		relations []termtypes.ConceptRelation
		moves     bool
	}{
		{name: "the same set again", concepts: base, relations: relations},
		{
			name:      "the same set in another order",
			concepts:  []termtypes.Concept{base[1], base[0]},
			relations: relations,
		},
		{
			name:      "a reworded definition",
			concepts:  []termtypes.Concept{concept("c1", "The kapi loop.", "convergence"), base[1]},
			relations: relations,
			moves:     true,
		},
		{
			name:      "an added term",
			concepts:  []termtypes.Concept{concept("c1", "The loop.", "convergence", "converge"), base[1]},
			relations: relations,
			moves:     true,
		},
		{
			name:      "a deleted concept",
			concepts:  []termtypes.Concept{base[0]},
			relations: relations,
			moves:     true,
		},
		{
			name:      "a removed relation",
			concepts:  base,
			relations: nil,
			moves:     true,
		},
		{
			name:      "a relabelled relation",
			concepts:  base,
			relations: []termtypes.ConceptRelation{{ID: "r1", SourceID: "c1", TargetID: "c2", RelationType: "BROADER"}},
			moves:     true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TermsComponent(tt.concepts, tt.relations)
			if tt.moves {
				assert.NotEqual(t, component, got)
				return
			}
			assert.Equal(t, component, got)
		})
	}
}

func TestTermsComponentIsEmptyForAnEmptyVocabulary(t *testing.T) {
	assert.Empty(t, TermsComponent(nil, nil),
		"a workspace with no terminology makes no claim, which compares as unknown rather than as a difference")
}

// TestConceptTermOrderIsNotIdentity pins the one non-obvious property: a store
// returns a concept's terms in insertion order, and re-reading the same concept
// must hash the same however that order came out.
func TestConceptTermOrderIsNotIdentity(t *testing.T) {
	forward := concept("c1", "The loop.", "convergence", "converge")
	reversed := concept("c1", "The loop.")
	reversed.Terms = []termtypes.Term{forward.Terms[1], forward.Terms[0]}
	assert.Equal(t,
		TermsComponent([]termtypes.Concept{forward}, nil),
		TermsComponent([]termtypes.Concept{reversed}, nil))
}

// TestDecisionIdentity_GoverningFingerprint: a record that gains a governing
// fingerprint is a change a store must write and the component must reflect,
// while a record carrying none keeps the identity it had before the field
// existed, so an upgrade moves no project's decisions component.
func TestDecisionIdentity_GoverningFingerprint(t *testing.T) {
	plain := decision("u1", "nb", "established")
	stamped := plain
	stamped.GoverningFingerprint = "fp-governing"
	restamped := plain
	restamped.GoverningFingerprint = "fp-moved"

	assert.False(t, SameDecision(plain, stamped), "gaining a fingerprint is a change")
	assert.NotEqual(t, DecisionIdentity(plain), DecisionIdentity(stamped))
	assert.False(t, SameDecision(stamped, restamped), "a decision re-made under a moved context is a change")
	assert.NotEqual(t, DecisionsComponent([]UnitDecision{stamped}), DecisionsComponent([]UnitDecision{restamped}))

	// A record without a fingerprint folds over exactly the fields it always
	// had: the new field leaves no trace on it.
	assert.Equal(t, ref.Identity(plain.Status, plain.Revision, plain.Basis, plain.ReviewState,
		plain.DecidedBy, plain.DecidedAt, plain.Note, "false", plain.Assignee), DecisionIdentity(plain))
}

// TestDecisionIdentity_RevisionPairing: a decision is about the pairing it
// names by revision, so a decision on a translation that differs from another
// in an inline code alone, or on a source that does, is another decision.
func TestDecisionIdentity_RevisionPairing(t *testing.T) {
	paired := decision("u1", "nb", "established")
	paired.Revision, paired.Basis = "r:1111111111111111", "r:aaaaaaaaaaaaaaaa"
	recoded := paired
	recoded.Revision = "r:2222222222222222"
	rebased := paired
	rebased.Basis = "r:bbbbbbbbbbbbbbbb"

	assert.False(t, SameDecision(paired, recoded), "a decision on another translation is a change")
	assert.False(t, SameDecision(paired, rebased), "a decision for another source is a change")
	assert.NotEqual(t, DecisionsComponent([]UnitDecision{paired}), DecisionsComponent([]UnitDecision{recoded}))
	assert.NotEqual(t, DecisionsComponent([]UnitDecision{paired}), DecisionsComponent([]UnitDecision{rebased}))

	swapped := paired
	swapped.Revision, swapped.Basis = paired.Basis, paired.Revision
	assert.NotEqual(t, DecisionIdentity(paired), DecisionIdentity(swapped), "the two halves are told apart by position")

	basis := paired.AsBasis(model.TargetStatusTranslated)
	assert.Equal(t, paired.Revision, basis.Revision, "a refused verdict kept as a basis keeps the pairing it was about")
	assert.Equal(t, paired.Basis, basis.Basis)
}

// TestAsBasis_DropsTheGoverningFingerprint: the fingerprint records the
// context a verdict was made under, so a refused verdict kept as a bare basis
// carries none.
func TestAsBasis_DropsTheGoverningFingerprint(t *testing.T) {
	d := decision("u1", "nb", "established")
	d.GoverningFingerprint = "fp-governing"
	basis := d.AsBasis(model.TargetStatusTranslated)
	assert.Empty(t, basis.GoverningFingerprint)
	assert.Empty(t, basis.ReviewState)
}
