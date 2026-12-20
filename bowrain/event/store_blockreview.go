package event

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

var _ store.BlockReviewStore = (*EventEmittingStore)(nil)

// ReviewBlock forwards the optional BlockReviewStore capability. A review that
// changes the block stages its block.updated, so the event commits with the
// block; one that only files its records announces no block.
func (s *EventEmittingStore) ReviewBlock(ctx context.Context, projectID, stream, blockID, variant string,
	judge func(*venue.StoredBlock, *venue.UnitDecision) (store.BlockReview, error),
) (*venue.StoredBlock, error) {
	rs, ok := s.inner.(store.BlockReviewStore)
	if !ok {
		return nil, fmt.Errorf("content store %T records no reviews", s.inner)
	}
	ctx, _ = auditoutbox.Ensure(ctx)
	var in staged
	sb, err := rs.ReviewBlock(ctx, projectID, stream, blockID, variant,
		func(current *venue.StoredBlock, prev *venue.UnitDecision) (store.BlockReview, error) {
			review, err := judge(current, prev)
			if err == nil && !review.KeepBlock {
				_, in = s.stage(ctx, platev.Event{
					Type:      platev.EventBlockUpdated,
					Source:    "store",
					ProjectID: projectID,
					Data:      map[string]string{"block_id": blockID},
				})
			}
			return review, err
		})
	s.settle(in, err)
	return sb, err
}
