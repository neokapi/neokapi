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
	// UnitDecisionsOf returns every latest decision on the named units, in no
	// order. A retired item's decisions are among them.
	UnitDecisionsOf(ctx context.Context, projectID, stream string, units []ItemUnit) ([]venue.UnitDecision, error)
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

// TranslationRef names one translation of a unit at one path: the variant is
// the edition key as text.
type TranslationRef struct {
	ItemName string
	Unit     string
	Variant  string
}

// RecordedWriter is who the venue records writing one revision of one
// translation by hand (edition_writers), at one path.
type RecordedWriter struct {
	TranslationRef
	Revision string
	Author   string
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

// DecisionChangesReader is the optional capability of a decision store that
// reads the part of a stream's ledger written since a position, so a client
// that already holds the ledger is sent what changed rather than all of it.
//
// A position is opaque to the client. It names a point in the store's own
// write order, and the store answers for every record written at or after it,
// a record committed late by a slow writer included. A record may therefore
// arrive twice, which a reader that reconciles last-writer-wins absorbs. A
// removed record is not reported: a pulled ledger only ever adds to and
// updates what a client holds.
type DecisionChangesReader interface {
	// ListUnitDecisionsSince returns the latest decision per (item, unit,
	// variant) written at or after since, ordered as ListUnitDecisions orders
	// them, and the position to ask from next time. since 0 reads the whole
	// ledger, and so does a position the store has not reached, as a store
	// restored from an earlier copy has not: the client's position is then
	// from a different history. A store that cannot read part of its ledger
	// returns the whole of it and position 0.
	ListUnitDecisionsSince(ctx context.Context, projectID, stream string, since int64) ([]venue.UnitDecision, int64, error)
}

// DecisionsComponentReader is the optional capability of a decision store
// that answers a stream's decisions component of the freshness ref
// (venue.DecisionsComponent over ListUnitDecisions) without reading the whole
// ledger each time. The answer is the one a read of the ledger at the time of
// the call would give.
type DecisionsComponentReader interface {
	DecisionsComponent(ctx context.Context, projectID, stream string) (string, error)
}
