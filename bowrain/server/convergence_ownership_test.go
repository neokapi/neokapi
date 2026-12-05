package server

import (
	"context"
	"testing"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blockingFuncs models a run that is still producing: its locale stays pending
// and production waits until the run's context ends.
func blockingFuncs(started chan<- struct{}) convergence.LoopFuncs {
	return convergence.LoopFuncs{
		Derive: func(ctx context.Context) (convergence.PassState, error) {
			return convergence.PassState{UnitTotals: map[string]int{"fr-FR": 10}, Pending: []string{"fr-FR"}}, nil
		},
		Produce: func(ctx context.Context, locale string, pass int, emit *convergence.Emitter) (convergence.PassProduction, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return convergence.PassProduction{}, ctx.Err()
		},
	}
}

// startOwnedRun starts a run on o the way StartRun does (owned by o, its loop
// cancelable through o) with the given loop functions, and returns the run and
// a channel that closes when the loop has written its terminal state.
func startOwnedRun(t *testing.T, o *convergenceOrchestrator, projectID string, funcs convergence.LoopFuncs) (*bstore.ConvergenceRun, <-chan struct{}) {
	t.Helper()
	run := &bstore.ConvergenceRun{ProjectID: projectID, Stream: "main", Trigger: "push", State: bstore.ConvergenceRunRunning, Owner: o.instanceID}
	require.NoError(t, o.server.ConvergenceRunStore.CreateRunGuarded(t.Context(), run))
	runCtx, cancel := context.WithCancel(context.Background())
	o.mu.Lock()
	o.cancels[run.ID] = cancel
	o.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		o.driveWith(runCtx, run, funcs)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return run, done
}

// TestConvergenceOwnership_RestartSparesAnotherTasksRun runs two orchestrators,
// two server tasks, over one PostgreSQL database. Task B restarting must not
// fail the run task A is driving, must fail a run whose task died, and a cancel
// that reaches task B must stop the loop on task A.
func TestConvergenceOwnership_RestartSparesAnotherTasksRun(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	for _, p := range []string{"proj-a", "proj-dead"} {
		require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{ID: p, Name: p}))
	}
	runStore := bstore.NewConvergenceRunStore(db.DB)

	newTask := func() *convergenceOrchestrator {
		s := &Server{ConvergenceRunStore: runStore}
		s.convergence = newConvergenceOrchestrator(s)
		// A short lease, so the test can outlive it while A keeps renewing.
		s.convergence.heartbeatInterval = 100 * time.Millisecond
		s.convergence.runLease = time.Second
		return s.convergence
	}

	taskA := newTask()
	taskA.StartHeartbeat()
	t.Cleanup(func() { taskA.Close(context.Background()) })

	started := make(chan struct{}, 1)
	liveRun, liveDone := startOwnedRun(t, taskA, "proj-a", blockingFuncs(started))
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("task A's run never started producing")
	}

	// A run whose task died: its heartbeat stopped well past the lease.
	stale := time.Now().Add(-time.Minute)
	deadRun := &bstore.ConvergenceRun{ProjectID: "proj-dead", Stream: "main", Trigger: "push", Owner: "task-that-died", HeartbeatAt: &stale}
	require.NoError(t, runStore.CreateRun(t.Context(), deadRun))

	// Outlive the lease, so only A's renewals keep its run alive.
	time.Sleep(2 * time.Second)

	// Task B starts, or restarts, and sweeps as the server does at startup.
	taskB := newTask()
	taskB.SweepInterruptedRuns(t.Context())

	got, err := runStore.GetRun(t.Context(), liveRun.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunRunning, got.State, "task B's restart must not fail task A's live run")
	got, err = runStore.GetRun(t.Context(), deadRun.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunFailed, got.State, "a run whose task stopped renewing it is swept")

	// A cancel request lands on task B, which does not drive the run. It
	// records the cancel, and task A stops its loop on its next heartbeat.
	asSeenByB, err := runStore.GetRun(t.Context(), liveRun.ID)
	require.NoError(t, err)
	signaled, err := taskB.Cancel(t.Context(), asSeenByB)
	require.NoError(t, err)
	assert.False(t, signaled, "task B drives no loop for the run")
	select {
	case <-liveDone:
	case <-time.After(10 * time.Second):
		t.Fatal("task A never stopped the loop of a run canceled on task B")
	}
	got, err = runStore.GetRun(t.Context(), liveRun.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunCanceled, got.State)
	assert.Equal(t, "canceled", got.Error)
	taskA.mu.Lock()
	assert.Empty(t, taskA.cancels, "task A no longer holds the run")
	taskA.mu.Unlock()
}

// TestConvergenceOwnership_ShutdownFailsOwnRunsOnly asserts a task that shuts
// down fails the runs it drives, at once, and leaves another task's runs alone.
func TestConvergenceOwnership_ShutdownFailsOwnRunsOnly(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	for _, p := range []string{"proj-a", "proj-b"} {
		require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{ID: p, Name: p}))
	}
	runStore := bstore.NewConvergenceRunStore(db.DB)
	newTask := func() *convergenceOrchestrator {
		s := &Server{ConvergenceRunStore: runStore}
		s.convergence = newConvergenceOrchestrator(s)
		return s.convergence
	}
	taskA, taskB := newTask(), newTask()
	runA, _ := startOwnedRun(t, taskA, "proj-a", blockingFuncs(make(chan struct{}, 1)))
	runB, _ := startOwnedRun(t, taskB, "proj-b", blockingFuncs(make(chan struct{}, 1)))

	taskA.Close(t.Context())

	got, err := runStore.GetRun(t.Context(), runA.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunFailed, got.State)
	assert.Equal(t, "interrupted by server shutdown", got.Error)
	got, err = runStore.GetRun(t.Context(), runB.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunRunning, got.State)
}
