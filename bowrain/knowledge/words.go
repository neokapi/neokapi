package knowledge

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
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

// WordsOp returns the last of a change-set's ops that writes what the concept
// says (SameWords), nil when none does. Its CreatedBy is who wrote it,
// whoever merged the change-set.
//
// before is the concept as it was before its words last changed, nil where
// nothing records it. An op that sends a term again under the same text says
// by itself only that some field of the term changed; before tells whether
// that was one of its words.
func WordsOp(ops []*ChangeSetOp, conceptID string, before *termtypes.Concept) *ChangeSetOp {
	if conceptID == "" {
		return nil
	}
	var last *ChangeSetOp
	for _, op := range ops {
		if (last == nil || op.Seq > last.Seq) && conceptIDOf(*op) == conceptID && writesWords(*op, before) {
			last = op
		}
	}
	return last
}

func writesWords(op ChangeSetOp, before *termtypes.Concept) bool {
	switch op.Op {
	case OpConceptCreate, OpTermAdd, OpTermRemove:
		return true
	case OpConceptUpdate:
		var p ConceptUpdatePayload
		return decodePayload(op, &p) == nil && (p.Definition != nil || p.DoNotTranslate != nil)
	case OpTermUpdate:
		var p TermUpdatePayload
		if decodePayload(op, &p) != nil {
			return false
		}
		if before == nil || p.Term.Text != p.Text {
			return true
		}
		return slices.ContainsFunc(before.Terms, func(t termtypes.Term) bool {
			return t.Locale == p.Locale && t.Text == p.Text &&
				(t.CompetitorTerm != p.Term.CompetitorTerm || !sameForms(t.Forms, p.Term.Forms))
		})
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
