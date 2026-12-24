package knowledge

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// SameWords reports whether b says what a says: the same definition, the same
// do-not-translate mark, and the same terms in the same forms, each used or
// avoided as before. It decides who a concept's author is: the member whose
// write last changed it.
//
// A decision about a proposal is no change of the words: a proposed term
// that comes into use still says what its author wrote, and a proposed term
// that is taken out again never said anything. The notes, the relations, the
// advisory mark, the domain and the scope are not words either.
func SameWords(a, b termtypes.Concept) bool {
	if strings.TrimSpace(a.Definition) != strings.TrimSpace(b.Definition) || a.DoNotTranslate != b.DoNotTranslate {
		return false
	}
	type key struct {
		locale model.LocaleID
		text   string
	}
	before := make(map[key]termtypes.Term, len(a.Terms))
	for _, t := range a.Terms {
		before[key{t.Locale, t.Text}] = t
	}
	for _, t := range b.Terms {
		k := key{t.Locale, t.Text}
		was, ok := before[k]
		if !ok || was.CompetitorTerm != t.CompetitorTerm || !sameForms(was.Forms, t.Forms) {
			return false
		}
		if was.Status != t.Status && !accepts(was.Status, t.Status) {
			return false
		}
		delete(before, k)
	}
	for _, t := range before {
		if t.Status != model.TermProposed {
			return false
		}
	}
	return true
}

// sameForms compares two terms' surface forms, in any order.
func sameForms(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// accepts reports whether a status change brings a proposed term into use.
func accepts(from, to model.TermStatus) bool {
	if from != model.TermProposed {
		return false
	}
	switch to {
	case model.TermApproved, model.TermPreferred, model.TermAdmitted:
		return true
	}
	return false
}

// OpsByConcept groups a change-set's ops by the concept each changes. An op
// that changes none, such as one on a relation, is left out.
func OpsByConcept(ops []*ChangeSetOp) map[string][]*ChangeSetOp {
	out := map[string][]*ChangeSetOp{}
	for _, op := range ops {
		if id := conceptIDOf(*op); id != "" {
			out[id] = append(out[id], op)
		}
	}
	return out
}

// WordsOp returns the last of the ops a change-set holds on one concept
// (OpsByConcept) that changed what it says (SameWords), nil when none did. Its
// CreatedBy is who wrote it, whoever merged the change-set.
//
// The ops are applied in order, as the merge applies them, to before: the
// concept as it was before its words last changed. It is empty where the
// concept did not exist, so only a change-set that creates it changed what it
// says. It is nil where nothing records it.
//
// An op that does not apply there is judged by what it says itself
// (saysWords). guessed says that the op returned was.
func WordsOp(ctx context.Context, ops []*ChangeSetOp, conceptID string, before *termtypes.Concept) (last *ChangeSetOp, guessed bool) {
	if len(ops) == 0 {
		return nil, false
	}
	ops = slices.SortedStableFunc(slices.Values(ops), func(a, b *ChangeSetOp) int { return cmp.Compare(a.Seq, b.Seq) })
	draft := terms.NewInMemoryStore()
	if before != nil && before.ID == conceptID {
		if err := draft.AddConcept(ctx, deepCopyConcept(*before)); err != nil {
			return nil, false
		}
	}
	for _, op := range ops {
		was, held, wasErr := draft.GetConcept(ctx, conceptID)
		if !held && before != nil && op.Op != OpConceptCreate {
			continue
		}
		was = deepCopyConcept(was)
		err := applyTermsOp(ctx, draft, *op)
		is, _, isErr := draft.GetConcept(ctx, conceptID)
		wrote, guess := !SameWords(was, is), errors.Join(wasErr, err, isErr) != nil
		if guess {
			wrote = saysWords(*op)
		}
		if wrote && op.Op != OpConceptDelete {
			last, guessed = op, guess
		}
	}
	return last, guessed
}

// saysWords judges an op without the concept it changed. A term sent again is
// taken to say something new. The status a term had is the op's own word for
// it, and a merge refuses an op whose word is wrong.
func saysWords(op ChangeSetOp) bool {
	switch op.Op {
	case OpConceptCreate, OpTermAdd, OpTermUpdate:
		return true
	case OpConceptUpdate:
		var p ConceptUpdatePayload
		return decodePayload(op, &p) == nil && (p.Definition != nil || p.DoNotTranslate != nil)
	case OpTermRemove:
		var p TermRemovePayload
		return decodePayload(op, &p) == nil && p.From != model.TermProposed
	case OpTermStatus:
		var p TermStatusPayload
		return decodePayload(op, &p) == nil && !accepts(p.From, p.To)
	}
	return false
}

// Concept is the concept as the revision recorded it, nil for a revision
// that records a deletion.
func (r *ConceptRevision) Concept() *termtypes.Concept {
	var snap conceptSnapshot
	if r == nil || json.Unmarshal(r.Snapshot, &snap) != nil {
		return nil
	}
	return snap.Concept
}
