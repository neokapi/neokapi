package server

import (
	"context"
	"testing"
	"time"

	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A run whose process died is failed by the sweep. A push that joined it is
// recorded and never derived, and the run's own end, which would have started
// the follow-up, died with the process. The sweep starts the follow-up, so the
// pushed content converges without another push.
func TestSweepInterruptedRuns_StartsTheFollowUp(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("swept-run")
	o := h.s.convergence

	stale := time.Now().Add(-5 * time.Minute)
	dead := &bstore.ConvergenceRun{
		ProjectID: p, Stream: "main", Trigger: "push",
		State: bstore.ConvergenceRunRunning, Owner: "task-that-died", HeartbeatAt: &stale,
	}
	require.NoError(t, h.runs.CreateRunGuarded(ctx, dead))

	// A push lands while the dead run still holds the project's one-run
	// guard: it joins that run and starts nothing.
	h.addItem(p, "c.json", "Charlie", 3)
	require.NoError(t, h.s.startOnPushRun(pushEvent(p), "push"))
	require.Len(t, h.runsOf(p), 1, "the push joined the run that holds the guard")

	o.SweepInterruptedRuns(ctx)

	got, err := h.runs.GetRun(ctx, dead.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunFailed, got.State, "the sweep fails the run no process drives")
	require.Eventually(t, func() bool { return h.frenchTargets(p, "Charlie") == 3 }, 30*time.Second, 50*time.Millisecond,
		"the content pushed into the swept run converges without another push")
	require.Eventually(t, func() bool {
		for _, r := range h.runsOf(p) {
			if r.State == bstore.ConvergenceRunRunning {
				return false
			}
		}
		return true
	}, 30*time.Second, 50*time.Millisecond)
	assert.Len(t, h.runsOf(p), 2, "one follow-up run after the swept one")
}

// A sweep that frees a project with nothing underived starts nothing.
func TestSweepInterruptedRuns_StartsNothingWhenNothingWaits(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("swept-idle")
	o := h.s.convergence

	stale := time.Now().Add(-5 * time.Minute)
	dead := &bstore.ConvergenceRun{
		ProjectID: p, Stream: "main", Trigger: "cli",
		State: bstore.ConvergenceRunRunning, Owner: "task-that-died", HeartbeatAt: &stale,
	}
	require.NoError(t, h.runs.CreateRunGuarded(ctx, dead))

	o.SweepInterruptedRuns(ctx)

	active, err := h.runs.ActiveRun(ctx, p, "main")
	require.NoError(t, err)
	assert.Nil(t, active, "no push waits, so no run starts")
	assert.Len(t, h.runsOf(p), 1)
}

// A server that stops fails the runs it drives, and their follow-up never
// starts. The next server to start starts it for each project whose pushes no
// run has derived, so the content pushed into a run failed at shutdown
// converges without another push.
func TestStartAwaitedFollowUps_AfterAShutdown(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("shut-down")
	o := h.s.convergence

	run := &bstore.ConvergenceRun{
		ProjectID: p, Stream: "main", Trigger: "push",
		State: bstore.ConvergenceRunRunning, Owner: o.instanceID,
	}
	require.NoError(t, h.runs.CreateRunGuarded(ctx, run))
	h.addItem(p, "c.json", "Charlie", 3)
	require.NoError(t, h.s.startOnPushRun(pushEvent(p), "push"))

	// While the run is running, nothing awaits a follow-up.
	o.StartAwaitedFollowUps(ctx)
	require.Len(t, h.runsOf(p), 1, "a project with a running run starts no other")

	o.Close(ctx)
	got, err := h.runs.GetRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, bstore.ConvergenceRunFailed, got.State, "the stopping server fails the run it drives")

	next := h.server(h.s.JobQueue, h.s.EventBus)
	next.convergence.StartAwaitedFollowUps(ctx)
	require.Eventually(t, func() bool { return h.frenchTargets(p, "Charlie") == 3 }, 30*time.Second, 50*time.Millisecond,
		"the content pushed into the run failed at shutdown converges without another push")
	require.Eventually(t, func() bool {
		for _, r := range h.runsOf(p) {
			if r.State == bstore.ConvergenceRunRunning {
				return false
			}
		}
		return true
	}, 30*time.Second, 50*time.Millisecond)
	assert.Len(t, h.runsOf(p), 2, "one follow-up run after the one failed at shutdown")
}
