package server

import (
	"context"
	"testing"
	"time"

	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A run on a branch stream holds that stream only. A push to main starts
// main's own run, which converges the pushed content while the branch run is
// still running.
func TestRunPerStream_ABranchRunLeavesMainFree(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("branch-and-main")
	o := h.s.convergence

	branch := &bstore.ConvergenceRun{
		ProjectID: p, Stream: "feature", Trigger: "push",
		State: bstore.ConvergenceRunRunning, Owner: o.instanceID,
	}
	require.NoError(t, h.runs.CreateRunGuarded(ctx, branch))

	h.addItem(p, "c.json", "Charlie", 3)
	require.NoError(t, h.s.startOnPushRun(pushEvent(p), "push"))

	active, err := h.runs.ActiveRun(ctx, p, "main")
	require.NoError(t, err)
	require.NotNil(t, active, "the push to main started main's run")
	assert.NotEqual(t, branch.ID, active.ID)
	got := h.await(active.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, got.State)
	assert.Equal(t, 3, h.frenchTargets(p, "Charlie"))

	still, err := h.runs.GetRun(ctx, branch.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunRunning, still.State, "main's run left the branch run alone")
}

// The follow-up starts a run for every stream with a push no run has read,
// main first, rather than one stream at a time.
func TestRunPerStream_FollowUpStartsEveryStreamMainFirst(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("two-streams")
	o := h.s.convergence

	o.recordPush(ctx, p, "feature")
	o.recordPush(ctx, p, "main")
	o.startFollowUpRun(ctx, p)

	runs := h.runsOf(p)
	require.Len(t, runs, 2, "one follow-up run per stream")
	byStream := map[string]*bstore.ConvergenceRun{}
	for _, r := range runs {
		byStream[r.Stream] = r
	}
	require.Contains(t, byStream, "main")
	require.Contains(t, byStream, "feature")
	assert.False(t, byStream["main"].CreatedAt.After(byStream["feature"].CreatedAt), "main starts first")
	for _, r := range runs {
		h.await(r.ID)
	}
	require.Eventually(t, func() bool { return h.frenchTargets(p, "Alpha") == 3 }, 30*time.Second, 50*time.Millisecond)
}
