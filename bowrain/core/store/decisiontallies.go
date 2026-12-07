package store

import (
	"context"
	"time"
)

// DecisionTallyQuery asks for a stream's decisions counted per decider and
// item, or per UTC day and item when ByDay is set. Items, when non-nil, keeps
// the decisions on those items, by name; Since drops the ones decided before
// it.
type DecisionTallyQuery struct {
	ProjectID string
	Stream    string
	ByDay     bool
	Items     []string
	Since     time.Time
}

// DecisionTallyRow is one count of a decision tally.
type DecisionTallyRow struct {
	DecidedBy string
	// Day is the UTC date, YYYY-MM-DD, for a tally by day.
	Day       string
	ItemName  string
	Decisions int
}

// DecisionTallier is the optional capability of a decision store that counts
// its ledger in one grouped query (core/contextnav.DecisionTallyIndex), for
// the people and time lenses.
type DecisionTallier interface {
	TallyDecisions(ctx context.Context, q DecisionTallyQuery) ([]DecisionTallyRow, error)
	// TallyReviewsWaiting counts, per assignee, the decisions assigned for
	// review that no review has settled, on the named items (nil is every
	// item).
	TallyReviewsWaiting(ctx context.Context, projectID, stream string, items []string) (map[string]int, error)
}

// DecisionTallies finds the DecisionTallier a content store offers, looking
// through the stores that wrap another (Unwrap), as DecisionIndex does.
func DecisionTallies(s any) (DecisionTallier, bool) {
	for s != nil {
		if r, ok := s.(DecisionTallier); ok {
			return r, true
		}
		inner, ok := s.(interface{ Unwrap() ContentStore })
		if !ok {
			return nil, false
		}
		s = inner.Unwrap()
	}
	return nil, false
}
