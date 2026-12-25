package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
)

// A view of some items does not see the work its stream holds, so it parks
// with the hold's reason rather than ending converged. A completed source
// review releases the work held on source and starts the stream's run.
func TestSourceHold_AViewParksWhileItsStreamHoldsWork(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("source-hold")

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, first.State)
	h.awaitSettled(p)

	// b.json's work in French waits for its source.
	require.NoError(t, h.runs.HoldWork(ctx, p, "main", "fr", []string{"b.json"}, convergence.StallSourceNotReady))

	// A change reaches a.json alone: its view passes, and parks on the
	// stream's held work.
	h.s.convergence.markReach(ctx, []platgraph.ReachedItem{{ProjectID: p, Stream: "main", Item: "a.json"}}, false, nil)
	view := h.awaitView(p, first.ID)
	assert.Equal(t, triggerReconcile, view.Trigger)
	assert.Equal(t, bstore.ConvergenceRunParked, view.State, "the stream holds work the view did not see")
	assert.Equal(t, convergence.StallSourceNotReady, view.StallReason)
	assert.Equal(t, []string{"b.json/fr"}, h.held(p, convergence.StallSourceNotReady))

	// The source review completes: the held work is released and the
	// stream's run converges.
	require.NoError(t, h.s.releaseSourceHolds(platev.Event{Type: platev.EventSourceReviewCompleted, ProjectID: p}))
	released := h.awaitRelease(p, view.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
	assert.Empty(t, h.held(p, convergence.StallSourceNotReady))
}
