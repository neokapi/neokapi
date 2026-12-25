package terms

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// knownTermStatuses is the term lifecycle vocabulary (model.Term* constants).
var knownTermStatuses = map[model.TermStatus]bool{
	model.TermProposed:   true,
	model.TermApproved:   true,
	model.TermPreferred:  true,
	model.TermAdmitted:   true,
	model.TermDeprecated: true,
	model.TermForbidden:  true,
}

// KnownTermStatus reports whether s is one of the model.Term* lifecycle statuses.
func KnownTermStatus(s model.TermStatus) bool {
	return knownTermStatuses[s]
}

// ValidateTransition validates a term status transition under the framework's
// transition policy (AD-021). The policy disallows no transition outright,
// history is the guard, not a trap, so the only rejections are unknown
// statuses on either side. A no-op transition (same → same) is valid.
//
// ValidateTransition applies to *transitions*: a term whose status changes
// from one lifecycle state to another. Imports (TBX, CSV, JSON, ktb) and
// AddConcept set state directly without passing through this policy, an
// import reproduces an externally authored terms as-is rather than
// re-deriving its history, so AddConcept only checks that each status is a
// known value (see validateConceptTermStatuses).
//
// Whether a valid transition additionally requires governance (a reviewed
// change-set on the platform) is a separate question answered by
// IsGovernedTransition.
func ValidateTransition(from, to model.TermStatus) error {
	if !KnownTermStatus(from) {
		return fmt.Errorf("unknown term status %q", from)
	}
	if !KnownTermStatus(to) {
		return fmt.Errorf("unknown term status %q", to)
	}
	return nil
}

// IsGovernedTransition reports whether a term status transition is governed,
// that is, whether a platform must route it through a reviewed change-set
// rather than applying it directly (AD-021). Governed transitions are any
// transition *to* forbidden or preferred (banning a term, changing the
// preferred term) and any transition *from* forbidden (a banned term cannot
// silently return to use). A no-op transition (same → same) is never
// governed. Callers must validate the transition with ValidateTransition
// first; unknown statuses are reported as not governed.
func IsGovernedTransition(from, to model.TermStatus) bool {
	if from == to {
		return false
	}
	if to == model.TermForbidden || to == model.TermPreferred {
		return true
	}
	return from == model.TermForbidden
}

// IsGovernedStatus reports whether adding or removing a term with this
// status requires review. The status alone cannot identify a reviewer.
func IsGovernedStatus(s model.TermStatus) bool {
	return s == model.TermForbidden || s == model.TermPreferred
}

// IsGovernedTerm reports whether adding or removing t requires review: its
// status is governed, or it is a rival's name.
func IsGovernedTerm(t termtypes.Term) bool {
	return IsGovernedStatus(t.Status) || t.CompetitorTerm
}

// GovernedCreate reports whether creating a concept with these terms requires
// review.
func GovernedCreate(terms []termtypes.Term) bool {
	return slices.ContainsFunc(terms, IsGovernedTerm)
}

// GovernedEdit says what of an edit that turns the concept old into next
// requires review, or "" when the edit is ordinary. Every path that writes an
// edit without review asks it of the whole edit: two changes that are each
// ordinary can add up to one that is not.
func GovernedEdit(old, next termtypes.Concept) string {
	switch {
	case governedTerms(old.Terms, next.Terms):
		return "a term status transition to or from forbidden or preferred, or the removal of a rival's name"
	case rescopedTerms(old.Terms, next.Terms):
		return "a change to where or when a term applies, or to its competitor mark"
	case reworded(old, next):
		return "a change to the case or the other forms of a term under a rule"
	case old.DoNotTranslate != next.DoNotTranslate:
		return "setting or clearing a concept's do-not-translate flag"
	case governs(next) && !sameReach(old, next):
		return "a change to where a governed term applies, or to whether it fails a check"
	}
	return ""
}

// governs reports whether c holds a term rule that takes a review.
func governs(c termtypes.Concept) bool {
	return c.DoNotTranslate || GovernedCreate(c.Terms)
}

// sameReach reports whether the rules of two concepts hold at the same point and
// for the same texts, and fail a check alike.
func sameReach(a, b termtypes.Concept) bool {
	return a.Profile() == b.Profile() && maps.Equal(a.Coordinates(), b.Coordinates()) &&
		a.TextScope() == b.TextScope() && a.Advisory == b.Advisory
}

// governedTerms reports whether replacing oldTerms with newTerms entails a
// governed addition, removal or change of status. Terms are matched by
// locale and lowercased text, the identity a change-set op names a term by.
func governedTerms(oldTerms, newTerms []termtypes.Term) bool {
	oldByKey := make(map[termtypes.TermKey]termtypes.Term, len(oldTerms))
	for _, t := range oldTerms {
		oldByKey[termtypes.TermIdentity(t)] = t
	}
	newByKey := make(map[termtypes.TermKey]termtypes.Term, len(newTerms))
	for _, t := range newTerms {
		newByKey[termtypes.TermIdentity(t)] = t
		from := model.TermStatus("")
		if prev, ok := oldByKey[termtypes.TermIdentity(t)]; ok {
			from = prev.Status
		}
		if IsGovernedTransition(from, t.Status) {
			return true
		}
	}
	for k, prev := range oldByKey {
		if _, ok := newByKey[k]; !ok && IsGovernedTerm(prev) {
			return true
		}
	}
	return false
}

// rescopedTerms reports whether replacing oldTerms with newTerms changes where
// or when a term applies, or whether it is a rival's name. A term of both lists,
// matched as governedTerms matches them, keeps its validity and its competitor
// mark, and a term with a new identity has neither. A new wording of a term that
// has one is therefore such a change: the validity or the mark would come to
// stand on another word.
func rescopedTerms(oldTerms, newTerms []termtypes.Term) bool {
	return slices.ContainsFunc(newTerms, func(t termtypes.Term) bool {
		held := false
		for _, prev := range oldTerms {
			if termtypes.TermIdentity(prev) != termtypes.TermIdentity(t) {
				continue
			}
			held = true
			if prev.CompetitorTerm == t.CompetitorTerm && sameValidity(prev.Validity, t.Validity) {
				return false
			}
		}
		return held || t.CompetitorTerm || !sameValidity(nil, t.Validity)
	})
}

// reworded reports whether next writes a term of old in another case or gives it
// other forms, where a rule holds for them before the edit or after it. The case
// counts for every governed term. The forms count for a word to avoid, a rival's
// name and the terms of a do-not-translate concept. Those of any other term only
// help to find it. Terms are matched as governedTerms matches them.
func reworded(old, next termtypes.Concept) bool {
	kept := old.DoNotTranslate || next.DoNotTranslate
	formsCount := func(t termtypes.Term) bool {
		return kept || t.Status == model.TermForbidden || t.CompetitorTerm
	}
	return slices.ContainsFunc(next.Terms, func(t termtypes.Term) bool {
		changed := false
		for _, prev := range old.Terms {
			if termtypes.TermIdentity(prev) != termtypes.TermIdentity(t) {
				continue
			}
			if (prev.Text == t.Text || !kept && !IsGovernedTerm(prev) && !IsGovernedTerm(t)) &&
				(sameForms(prev, t) || !formsCount(prev) && !formsCount(t)) {
				return false
			}
			changed = true
		}
		return changed
	})
}

// sameForms reports whether two terms have the same other forms, in any order.
// Case is a difference: a rule can match its words in the case they are written
// in (profile.TermRule.MatchesCase).
func sameForms(a, b termtypes.Term) bool {
	forms := func(t termtypes.Term) []string { return slices.Sorted(slices.Values(NormalizeForms(t.Text, t.Forms))) }
	return slices.Equal(forms(a), forms(b))
}

// sameValidity reports whether two validities hold at the same points. Dates
// are compared as instants, and an empty validity is none.
func sameValidity(a, b *graph.Validity) bool {
	var none graph.Validity
	if a == nil {
		a = &none
	}
	if b == nil {
		b = &none
	}
	at := func(x, y *time.Time) bool {
		if x == nil || y == nil {
			return x == y
		}
		return x.Equal(*y)
	}
	return at(a.ValidFrom, b.ValidFrom) && at(a.ValidTo, b.ValidTo) && maps.Equal(a.Tags, b.Tags)
}
