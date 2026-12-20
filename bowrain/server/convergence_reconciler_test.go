package server

import (
	"context"
	"testing"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests drive the reconciler against PostgreSQL (the outage harness):
// stream leases, the views a stopped or crashed server leaves open, the
// marked work it takes, and main-first production.

// blockingFuncs models a view that is still producing: its locale stays
// pending and production waits until the drive's context ends.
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

// unreadStreams returns the project's streams the reconciler would take for
// marked work now.
func unreadStreams(ctx context.Context, rs *bstore.ConvergenceRunStore, projectID string) ([]string, error) {
	now := time.Now()
	all, err := rs.StreamsWithWork(ctx, now, now, 100)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range all {
		if c.ProjectID == projectID {
			out = append(out, c.Stream)
		}
	}
	return out, nil
}

// reconciling starts a second server's reconciler over the harness database,
// driving its views with funcs when funcs is set.
func (h *outageHarness) reconciling(funcs func(*bstore.ConvergenceRun) convergence.LoopFuncs) *Server {
	h.t.Helper()
	s := h.server(h.s.JobQueue, nil)
	s.convergence.funcsFor = funcs
	s.convergence.StartReconciler()
	h.t.Cleanup(func() { s.convergence.Close(context.Background()) })
	return s
}

// leaseOf returns the stream's lease holder, or "" when the lease is free.
func (h *outageHarness) leaseOf(projectID, stream string) string {
	h.t.Helper()
	var owner string
	err := h.db.QueryRowContext(h.t.Context(),
		`SELECT lease_owner FROM convergence_streams WHERE project_id = $1 AND stream = $2`, projectID, stream).Scan(&owner)
	if err != nil {
		return ""
	}
	return owner
}

// A server that stops leaves the view it drives open and gives up the
// stream's lease. The next server adopts the same view and converges it, so a
// deploy neither fails a run nor loses the work it read.
func TestReconciler_AStoppingServerLeavesItsViewForTheNext(t *testing.T) {
	h := newOutageHarness(t)
	h.s.convergence.Close(context.Background()) // this test brings its own servers
	ctx := context.Background()
	p := h.project("handed-over")

	started := make(chan struct{}, 1)
	first := h.reconciling(func(*bstore.ConvergenceRun) convergence.LoopFuncs { return blockingFuncs(started) })
	view, opened, err := first.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.True(t, opened)
	select {
	case <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("the first server never took the view")
	}
	assert.Equal(t, first.convergence.instanceID, h.leaseOf(p, "main"))

	first.convergence.Close(ctx)
	got, err := h.runs.GetRun(ctx, view.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunRunning, got.State, "a stopping server leaves its view open")
	assert.Empty(t, h.leaseOf(p, "main"), "and gives up the stream at once")

	h.reconciling(nil)
	assert.Equal(t, bstore.ConvergenceRunConverged, h.await(view.ID).State)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Equal(t, 1, h.runCount(p), "the next server adopted the view")
	require.Eventually(t, func() bool { return h.leaseOf(p, "main") == "" }, 10*time.Second, 25*time.Millisecond)
}

// A server that crashed leaves its lease to expire. Until then its stream is
// left alone; afterwards the next server adopts the view and converges it.
func TestReconciler_ACrashedServersStreamWaitsForItsLease(t *testing.T) {
	h := newOutageHarness(t)
	// This test brings its own servers: the harness's reconciler would take
	// the stream as soon as its view is open, before the crashed server's
	// lease is in place.
	h.s.convergence.Close(context.Background())
	ctx := context.Background()
	p := h.project("crashed")

	view := &bstore.ConvergenceRun{ProjectID: p, Stream: "main", Trigger: "push", State: bstore.ConvergenceRunRunning}
	require.NoError(t, h.runs.CreateRunGuarded(ctx, view))
	now := time.Now()
	took, err := h.runs.TakeStream(ctx, p, "main", "task-that-crashed", now.Add(time.Hour), now)
	require.NoError(t, err)
	require.True(t, took)

	o := h.server(h.s.JobQueue, nil).convergence
	o.reconcile(ctx)
	assert.False(t, o.isWorking(streamKey{p, "main"}), "a live lease keeps other servers off the stream")
	assert.Equal(t, "task-that-crashed", h.leaseOf(p, "main"))

	// The lease runs out, and the next server adopts the view.
	_, err = h.db.ExecContext(ctx, `UPDATE convergence_streams SET lease_until = '' WHERE project_id = $1`, p)
	require.NoError(t, err)
	h.reconciling(nil)
	assert.Equal(t, bstore.ConvergenceRunConverged, h.await(view.ID).State)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Equal(t, 1, h.runCount(p))
}

// A cancel that reaches another server closes the view; the server driving it
// sees the cancel when it renews the stream's lease, and stops.
func TestReconciler_ACancelElsewhereStopsTheDrive(t *testing.T) {
	h := newOutageHarness(t)
	h.s.convergence.Close(context.Background())
	ctx := context.Background()
	p := h.project("canceled-elsewhere")

	started := make(chan struct{}, 1)
	driver := h.server(h.s.JobQueue, nil)
	driver.convergence.funcsFor = func(*bstore.ConvergenceRun) convergence.LoopFuncs { return blockingFuncs(started) }
	driver.convergence.leaseRenewEvery = 50 * time.Millisecond
	driver.convergence.StartReconciler()
	t.Cleanup(func() { driver.convergence.Close(context.Background()) })

	view, _, err := driver.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	<-started

	other := h.server(h.s.JobQueue, nil)
	signaled, err := other.convergence.Cancel(ctx, view)
	require.NoError(t, err)
	assert.False(t, signaled, "the other server drives no loop of the view")
	got := h.await(view.ID)
	assert.Equal(t, bstore.ConvergenceRunCanceled, got.State)
	require.Eventually(t, func() bool { return h.leaseOf(p, "main") == "" }, 10*time.Second, 25*time.Millisecond,
		"the driving server stopped and gave up the stream")
}

// Marked work on a project that converges on push opens a view of its own,
// one per stream, main first. A manual project's marks wait for a
// converge-now. The reconciler is stopped while the marks are made and then
// runs one pass by hand, so both streams are candidates in the same pass.
func TestReconciler_MarkedWorkOpensAViewMainFirst(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("marked")
	manual := h.project("manual")
	proj, err := h.cs.GetProject(ctx, manual)
	require.NoError(t, err)
	proj.ConvergePolicy = platstore.ConvergePolicyManual
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	h.s.convergence.Close(ctx)
	o := h.server(h.s.JobQueue, nil).convergence
	o.markSettle = 0
	o.markWork(ctx, manual, "main", bstore.WorkMark{Kind: bstore.WorkDraft, Source: true})
	o.markWork(ctx, p, "feature", bstore.WorkMark{})
	o.markWork(ctx, p, "main", bstore.WorkMark{Kind: bstore.WorkDraft, Source: true})
	o.reconcile(ctx)
	t.Cleanup(func() { o.Close(context.Background()) })

	require.Eventually(t, func() bool { return h.runCount(p) == 2 }, 30*time.Second, 50*time.Millisecond)
	byStream := map[string]*bstore.ConvergenceRun{}
	for _, r := range h.runsOf(p) {
		byStream[r.Stream] = h.await(r.ID)
		assert.Equal(t, triggerReconcile, r.Trigger)
	}
	require.Contains(t, byStream, "main")
	require.Contains(t, byStream, "feature")
	assert.False(t, byStream["main"].CreatedAt.After(byStream["feature"].CreatedAt), "main is taken first")
	assert.Equal(t, bstore.ConvergenceRunConverged, byStream["main"].State)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Zero(t, h.runCount(manual), "a manual project converges on demand only")

	// The views answered the marks: the reconciler has nothing left to take.
	future := time.Now().Add(time.Hour)
	left, err := h.runs.StreamsWithWork(ctx, time.Now(), future, 100)
	require.NoError(t, err)
	for _, c := range left {
		assert.NotEqual(t, p, c.ProjectID, "stream %s still has work", c.Stream)
	}
}

// A branch's drafts wait while main's drafts are queued, and are queued once
// main's have started.
func TestReconciler_ABranchQueuesBehindMain(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("branch-behind-main")
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)

	// Main's draft is queued on a queue no worker reads.
	s := h.server(jobs.NewChannelQueue(16), nil)
	ids, err := s.createTranslationJobs(ctx, proj, "main", []string{"a.json"}, []string{"fr"}, "push-main", "_anon", "")
	require.NoError(t, err)
	require.Len(t, ids, 1)

	var logged []string
	emit := convergence.NewEmitter(func(ev convergence.Event) { logged = append(logged, ev.Message) })
	waited := make(chan error, 1)
	go func() { waited <- s.convergence.awaitMainDrafts(ctx, p, "feature", emit) }()
	select {
	case err := <-waited:
		t.Fatalf("the branch did not wait for main's queued draft: %v", err)
	case <-time.After(2 * convergePollInterval):
	}
	require.NoError(t, s.convergence.awaitMainDrafts(ctx, p, "main", emit), "main never waits")

	claimed, _, err := h.jobs.ClaimJob(ctx, ids[0])
	require.NoError(t, err)
	require.True(t, claimed)
	select {
	case err := <-waited:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the branch kept waiting after main's draft started")
	}
	require.Len(t, logged, 1, "the wait is announced once")
}
