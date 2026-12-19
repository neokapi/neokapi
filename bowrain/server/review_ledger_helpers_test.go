package server

import (
	"context"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

// write files verdicts in the ledger on their own, with no status beside them,
// and takes them on to the content memory.
func (l *reviewLedger) write(ctx context.Context, decisions []venue.UnitDecision) {
	if _, err := l.srv.ContentStore.(platstore.DecisionStore).UpsertUnitDecisions(l.reviewed(ctx), l.projectID, l.stream, decisions); err != nil {
		panic(err)
	}
	l.promote(ctx, decisions)
}

// clearDraftBasis clears the mark of an answered draft, as a rejection does.
func (l *reviewLedger) clearDraftBasis(ctx context.Context, sb *venue.StoredBlock, locale string) {
	err := l.srv.ContentStore.(platstore.DecisionStore).RecordDraftBases(ctx, l.projectID, l.stream, []platstore.DraftBasis{{
		ItemName: sb.ItemName, Unit: sb.SourceID, Variant: locale,
	}})
	if err != nil {
		panic(err)
	}
}
