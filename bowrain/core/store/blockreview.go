package store

import (
	"context"

	"github.com/neokapi/neokapi/core/venue"
)

// BlockReview is what a review leaves: the decision records it files, and the
// draft marks it clears.
type BlockReview struct {
	Decisions []venue.UnitDecision
	// ClearDrafts names the units whose mark of an answered draft goes
	// (DraftBasis), so they are drafted again.
	ClearDrafts []DraftBasis
	// KeepBlock leaves the block as it is stored: the review moves no status
	// and only files its records.
	KeepBlock bool
}

// BlockReviewStore is the optional capability a review writes through: the
// status a decision moves and the record of the decision, in one write.
//
// Assert for it rather than for a concrete store type: the event-emitting
// decorator forwards it.
type BlockReviewStore interface {
	// ReviewBlock reads one block and the decision on record for one variant
	// of it, holds the block's row until the write ends, and passes both to
	// judge. prev is nil when no decision is on record. It then stores the
	// block as judge left it, unless the review keeps it, and files the
	// review's decisions. All of it lands or none does. An error judge returns
	// comes back with the block as it stands, and nothing is written.
	//
	// The block is written back to the row it was read from: the row keeps its
	// context hash, as WriteBackBlocks does.
	ReviewBlock(ctx context.Context, projectID, stream, blockID, variant string,
		judge func(current *venue.StoredBlock, prev *venue.UnitDecision) (BlockReview, error)) (*venue.StoredBlock, error)
}
