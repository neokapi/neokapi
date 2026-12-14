package server

import (
	"context"
	"testing"
	"time"

	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A run that read a push and then lost its process marked the push as read
// and never finished deriving it. Failing the run releases that read, so the
// follow-up run derives the push. These tests drive the real run loop and
// translation worker on PostgreSQL (the outage harness).

// readByDeadRun holds a run of the project, records a push that joins it, and
// has the run read the push, as its derive does before it produces.
func (h *outageHarness) readByDeadRun(o *convergenceOrchestrator, run *bstore.ConvergenceRun, word string) {
	h.t.Helper()
	ctx := context.Background()
	require.NoError(h.t, h.runs.CreateRunGuarded(ctx, run))
	h.addItem(run.ProjectID, word+".json", word, 3)
	require.NoError(h.t, h.s.startOnPushRun(pushEvent(run.ProjectID), "push"))
	require.Len(h.t, h.runsOf(run.ProjectID), 1, "the push joined the run that holds the guard")
	o.markPushesDerived(ctx, run)
	streams, err := h.runs.StreamsWithUnderivedPushes(ctx, run.ProjectID)
	require.NoError(h.t, err)
	require.Empty(h.t, streams, "the run has read the push")
}

// convergedByPush pushes an item to a new project and waits for the run the
// push starts to converge it, so the project holds a push a completed run read.
func (h *outageHarness) convergedByPush(name string) string {
	h.t.Helper()
	p := h.project(name)
	h.addItem(p, "c.json", "Charlie", 3)
	require.NoError(h.t, h.s.startOnPushRun(pushEvent(p), "push"))
	runs := h.runsOf(p)
	require.Len(h.t, runs, 1)
	require.Equal(h.t, bstore.ConvergenceRunConverged, h.await(runs[0].ID).State)
	require.Equal(h.t, 3, h.frenchTargets(p, "Charlie"))
	return p
}

// awaitIdle waits until no run of the project is running.
func (h *outageHarness) awaitIdle(projectID string) {
	h.t.Helper()
	require.Eventually(h.t, func() bool {
		for _, r := range h.runsOf(projectID) {
			if r.State == bstore.ConvergenceRunRunning {
				return false
			}
		}
		return true
	}, 30*time.Second, 50*time.Millisecond)
}

// The sweep fails a run whose process died after reading a push. The follow-up
// it starts derives the push, and a project whose run completed gets nothing.
func TestSweepInterruptedRuns_RederivesWhatTheDeadRunRead(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	o := h.s.convergence

	// A project whose run completed: its reads stand.
	done := h.convergedByPush("completed")

	p := h.project("read-then-died")
	stale := time.Now().Add(-5 * time.Minute)
	dead := &bstore.ConvergenceRun{
		ProjectID: p, Stream: "main", Trigger: "push",
		State: bstore.ConvergenceRunRunning, Owner: "task-that-died", HeartbeatAt: &stale,
	}
	h.readByDeadRun(o, dead, "Delta")

	o.SweepInterruptedRuns(ctx)

	got, err := h.runs.GetRun(ctx, dead.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunFailed, got.State)
	require.Eventually(t, func() bool { return h.frenchTargets(p, "Delta") == 3 }, 30*time.Second, 50*time.Millisecond,
		"the push the dead run read converges without another push")
	h.awaitIdle(p)
	assert.Len(t, h.runsOf(p), 2, "one follow-up run after the swept one")
	assert.Len(t, h.runsOf(done), 1, "the completed run's project starts nothing")
}

// A server that stops fails the run it drives after the run read a push. The
// next server to start starts the follow-up, which derives the push; a project
// whose run completed gets nothing.
func TestStartAwaitedFollowUps_RederivesWhatTheStoppedRunRead(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	o := h.s.convergence

	done := h.convergedByPush("completed")

	p := h.project("read-then-stopped")
	run := &bstore.ConvergenceRun{
		ProjectID: p, Stream: "main", Trigger: "push",
		State: bstore.ConvergenceRunRunning, Owner: o.instanceID,
	}
	h.readByDeadRun(o, run, "Echo")

	o.Close(ctx)
	got, err := h.runs.GetRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, bstore.ConvergenceRunFailed, got.State, "the stopping server fails the run it drives")

	next := h.server(h.s.JobQueue, h.s.EventBus)
	next.convergence.SweepInterruptedRuns(ctx)
	next.convergence.StartAwaitedFollowUps(ctx)
	require.Eventually(t, func() bool { return h.frenchTargets(p, "Echo") == 3 }, 30*time.Second, 50*time.Millisecond,
		"the push the stopped run read converges without another push")
	h.awaitIdle(p)
	assert.Len(t, h.runsOf(p), 2, "one follow-up run after the one failed at shutdown")
	assert.Len(t, h.runsOf(done), 1, "the completed run's project starts nothing")
}
