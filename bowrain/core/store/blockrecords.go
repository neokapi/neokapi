package store

import (
	"context"

	"github.com/neokapi/neokapi/core/venue"
)

// BlockRecordsReader is the optional capability a passage gathers its marks
// through: what is recorded about some blocks of one item. Each read is one
// query over the blocks it names and answers for those only, so an answer that
// shows a hundred blocks costs what it shows and not what the project holds.
//
// Assert for it rather than for a concrete store type: the event-emitting
// decorator forwards it.
type BlockRecordsReader interface {
	// DecisionsOn returns the decision on record for each of units, in each of
	// variants. A unit nobody has decided has none.
	DecisionsOn(ctx context.Context, projectID, stream, itemName string, units, variants []string) ([]venue.UnitDecision, error)
	// LatestContentChanges returns, by block id, the newest recorded change to
	// the content of the translation variant names (its edition key in text
	// form). A block with no recorded change is left out.
	LatestContentChanges(ctx context.Context, projectID, stream string, blockIDs []string, variant string) (map[string]BlockHistoryEntry, error)
}
