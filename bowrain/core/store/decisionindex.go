package store

import (
	"context"

	"github.com/neokapi/neokapi/core/venue"
)

// DecisionIndexReader is the optional capability of a decision store that
// answers the navigation questions about its ledger one bounded, indexed
// query at a time (core/contextnav.DecisionIndex): the decisions on one
// block, the decisions on a handful of blocks, and the decisions one person
// recorded. None of them reads the stream's whole ledger.
type DecisionIndexReader interface {
	// ListUnitDecisionsOn returns the latest decision on one unit of one item,
	// one per variant, ordered by variant.
	ListUnitDecisionsOn(ctx context.Context, projectID, stream, itemName, unit string) ([]venue.UnitDecision, error)
	// ListUnitDecisionsOnUnits returns a page of the latest decisions on the
	// named units, the newest first, and how many there are in all.
	ListUnitDecisionsOnUnits(ctx context.Context, projectID, stream string, units []ItemUnit, limit int) ([]venue.UnitDecision, int, error)
	// ListUnitDecisionsBy returns a page of the decisions one decider
	// recorded, the newest first, and how many there are in all.
	ListUnitDecisionsBy(ctx context.Context, projectID, stream, decidedBy string, limit int) ([]venue.UnitDecision, int, error)
}

// ItemUnit names one unit as the ledger keys it: the item and the unit's
// durable identity within it.
type ItemUnit struct {
	ItemName string
	Unit     string
}

// DecisionIndex finds the DecisionIndexReader a content store offers, looking
// through the stores that wrap another (Unwrap), as Governance does.
func DecisionIndex(s any) (DecisionIndexReader, bool) {
	for s != nil {
		if r, ok := s.(DecisionIndexReader); ok {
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
