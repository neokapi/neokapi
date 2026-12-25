package jobs

import (
	"context"
	"errors"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// newPushGovernor prepares a governor and judges a push from what the store
// holds, for the tests that look at the governor on its own. It reads on the
// store's pool and not on a push's transaction. movedFrom must be nil: a file
// moves only in a transition, which judges the push after the move.
func newPushGovernor(
	ctx context.Context,
	deps *WorkerDeps,
	projectID, stream, workspaceID string,
	source model.LocaleID,
	actor string,
	reach *PushReviewReach,
	staged []stagedGroup,
	decisions []venue.UnitDecision,
	movedFrom map[string]string,
) (*pushGovernor, error) {
	if movedFrom != nil {
		return nil, errors.New("a governor judged outside a transition moves no file")
	}
	g := preparePushGovernor(ctx, deps, projectID, workspaceID, source, actor, reach, staged, decisions, nil)
	var reads pushReads
	if deps != nil {
		reads, _ = deps.ContentStore.(pushReads)
	}
	if reads == nil && (len(staged) > 0 || len(decisions) > 0) {
		return nil, errors.New("this store cannot be read as a push is judged")
	}
	return g, g.judge(ctx, reads, projectID, stream, staged, decisions, nil)
}
