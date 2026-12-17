package knowledge

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
)

// DiffConcept splits the change from before to after, either of them nil for
// a concept that does not exist, into the governed part, as change-set ops,
// and the ordinary rest, as the concept without the governed part. Every op
// it returns is one IsGovernedOp reports as governed, so a change is
// classified here as it is in a change-set.
//
// A concept whose creation is governed waits whole, so ordinary is nil.
func DiffConcept(before, after *termtypes.Concept) (ordinary *termtypes.Concept, governed []ChangeSetOp, err error) {
	var ops diffOps
	switch {
	case after == nil && before == nil:
		return nil, nil, nil
	case after == nil:
		ops.add(OpConceptDelete, ConceptDeletePayload{ConceptID: before.ID})
		rest := *before
		ordinary = &rest
	case before == nil:
		if ops.add(OpConceptCreate, ConceptCreatePayload{Concept: *after}) {
			return nil, ops.governed, ops.err
		}
		rest := *after
		ordinary = &rest
	default:
		rest := *after
		rest.Terms = diffTerms(&ops, after.ID, before.Terms, after.Terms)
		if before.DoNotTranslate != after.DoNotTranslate {
			flag := after.DoNotTranslate
			if ops.add(OpConceptUpdate, ConceptUpdatePayload{ConceptID: after.ID, DoNotTranslate: &flag}) {
				rest.DoNotTranslate = before.DoNotTranslate
			}
		}
		ordinary = &rest
	}
	return ordinary, ops.governed, ops.err
}

// diffTerms adds the governed term changes of a concept to ops and returns
// its terms without them.
func diffTerms(ops *diffOps, conceptID string, before, after []termtypes.Term) []termtypes.Term {
	held := map[termtypes.TermKey]termtypes.Term{}
	for _, t := range before {
		key := termtypes.TermIdentity(t)
		// Of two entries for one term, the governed one is what a change
		// would lift.
		if at, ok := held[key]; !ok || !terms.IsGovernedStatus(at.Status) || t.Status == model.TermForbidden {
			held[key] = t
		}
	}
	var out []termtypes.Term
	kept := map[termtypes.TermKey]bool{}
	for _, t := range after {
		key := termtypes.TermIdentity(t)
		at, ok := held[key]
		kept[key] = true
		if !ok {
			if !ops.add(OpTermAdd, TermAddPayload{ConceptID: conceptID, Term: t}) {
				out = append(out, t)
			}
			continue
		}
		if at.Status != t.Status && ops.add(OpTermStatus, TermStatusPayload{
			ConceptID: conceptID, Locale: at.Locale, Text: at.Text, From: at.Status, To: t.Status,
		}) {
			t.Status = at.Status
		}
		out = append(out, t)
	}
	for _, t := range before {
		key := termtypes.TermIdentity(t)
		if kept[key] {
			continue
		}
		if ops.add(OpTermRemove, TermRemovePayload{ConceptID: conceptID, Locale: t.Locale, Text: t.Text, From: t.Status}) {
			out = append(out, t)
		}
	}
	return out
}

// DiffRelation is DiffConcept for a relation. A removal is ordinary, whatever
// the relation says. One that becomes a succession, or a succession that
// changes, is governed and waits whole.
func DiffRelation(before, after *termtypes.ConceptRelation) (ordinary *termtypes.ConceptRelation, governed []ChangeSetOp, err error) {
	if after == nil {
		return nil, nil, nil
	}
	if before != nil && SameRelation(*before, *after) {
		return after, nil, nil
	}
	var ops diffOps
	if ops.add(OpRelationAdd, RelationAddPayload{Relation: *after}) {
		return before, ops.governed, ops.err
	}
	return after, nil, ops.err
}

// SameRelation reports whether two relations say the same, whenever each was
// recorded.
func SameRelation(a, b termtypes.ConceptRelation) bool {
	b.CreatedAt = a.CreatedAt
	return reflect.DeepEqual(normalValidity(a), normalValidity(b))
}

func normalValidity(r termtypes.ConceptRelation) termtypes.ConceptRelation {
	if v := r.Validity; v != nil && v.ValidFrom == nil && v.ValidTo == nil && len(v.Tags) == 0 {
		r.Validity = nil
	}
	return r
}

// DependentRelation is the op that adds a relation with the concept it waits
// for.
func DependentRelation(r termtypes.ConceptRelation) (ChangeSetOp, error) {
	return newOp(OpRelationAdd, RelationAddPayload{Relation: r})
}

// diffOps collects the governed ops of a diff.
type diffOps struct {
	governed []ChangeSetOp
	err      error
}

// add keeps the op when it is governed, and reports whether it is. An op that
// cannot be classified counts as governed, and fails the diff.
func (d *diffOps) add(kind OpType, payload any) bool {
	op, err := newOp(kind, payload)
	governed := true
	if err == nil {
		governed, err = IsGovernedOp(op)
	}
	if err != nil {
		if d.err == nil {
			d.err = err
		}
		return true
	}
	if governed {
		d.governed = append(d.governed, op)
	}
	return governed
}

func newOp(kind OpType, payload any) (ChangeSetOp, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return ChangeSetOp{}, fmt.Errorf("encode %s: %w", kind, err)
	}
	return ChangeSetOp{Op: kind, Payload: data}, nil
}
