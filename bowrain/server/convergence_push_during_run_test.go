package server

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/resilience/aiguard"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests cover content that changes while a run is working: the real run
// loop, the real translation worker and PostgreSQL for every store, with only
// the AI service faked (the outage harness's fake), so its calls are counted.

// addItem stores an item of n blocks, each reading "<word> sentence number NNN".
func (h *outageHarness) addItem(projectID, name, word string, n int) {
	h.t.Helper()
	ctx := h.t.Context()
	require.NoError(h.t, h.cs.StoreItem(ctx, projectID, "main", &platstore.Item{Name: name, Format: "json", ItemType: "file"}))
	require.NoError(h.t, h.cs.StoreBlocksForItem(ctx, projectID, "main", name, numberedBlocks(word, n, -1, "")))
}

// numberedBlocks is n blocks of word; the block at index rewrite reads text
// instead.
func numberedBlocks(word string, n, rewrite int, text string) []*model.Block {
	blocks := make([]*model.Block, 0, n)
	for i := range n {
		src := sentence(word, i)
		if i == rewrite {
			src = text
		}
		blocks = append(blocks, model.NewBlock(fmt.Sprintf("%s.%02d", word, i), src))
	}
	return blocks
}

// sentence has a number of three digits, so that none is the beginning of another.
func sentence(word string, i int) string { return fmt.Sprintf("%s sentence number %03d", word, i) }

// pushEvent is the event a completed push on main publishes.
func pushEvent(projectID string) platev.Event {
	return platev.Event{
		ID: id.New(), Type: platev.EventPushCompleted, ProjectID: projectID, Source: "push",
		Data: map[string]string{"stream": "main"},
	}
}

// runsOf lists a project's runs.
func (h *outageHarness) runsOf(projectID string) []*bstore.ConvergenceRun {
	h.t.Helper()
	runs, err := h.runs.ListRuns(context.Background(), projectID, 50)
	require.NoError(h.t, err)
	return runs
}

// A push that lands after a view's last look at the project, while the view is
// still open, joins that view. The view ends without the pushed content, so
// the reconciler opens one more view for it, however many pushes joined.
func TestPushDuringRun_AfterTheLastDeriveOpensOneMoreView(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("late-push")
	o := h.s.convergence

	release := h.holdStream(p, "main")
	run := &bstore.ConvergenceRun{
		ProjectID: p, Stream: "main", Trigger: "push",
		State: bstore.ConvergenceRunRunning,
	}
	require.NoError(t, h.runs.CreateRunGuarded(ctx, run))

	derive := o.deriveFunc(p, "main", nil)
	var pushed atomic.Bool
	funcs := convergence.LoopFuncs{
		Derive: func(ctx context.Context) (convergence.PassState, error) {
			st, err := derive(ctx)
			if err == nil && len(st.Pending) == 0 && pushed.CompareAndSwap(false, true) {
				// The run has seen nothing pending and is about to end. Two
				// pushes land now and find it still running.
				h.addItem(p, "c.json", "Charlie", 3)
				for range 2 {
					require.NoError(t, h.s.startOnPushRun(pushEvent(p), "push"))
				}
			}
			return st, err
		},
		Produce: o.produceFunc(p, "main", run.ID),
	}
	o.driveWith(ctx, run, funcs)
	release()
	require.True(t, pushed.Load(), "the pushes landed after the run's last derive")

	got, err := h.runs.GetRun(ctx, run.ID)
	require.NoError(t, err)
	// The state is the one assertion this test has failed on, once, under
	// load. The message carries what decides the state, so a failure names
	// its cause.
	assert.Equal(t, bstore.ConvergenceRunConverged, got.State,
		"stall_reason=%q error=%q passes=%d hold_reason=%q breaker=%s",
		got.StallReason, got.Error, got.Passes, h.s.convergence.streamHoldReason(ctx, p, "main"),
		resilience.Default().Get(aiguard.BreakerName(outageFakeProvider), resilience.KindAI).State())
	assert.Zero(t, h.frenchTargets(p, "Charlie"), "the run ended before it saw the pushed item")

	require.Eventually(t, func() bool { return h.frenchTargets(p, "Charlie") == 3 }, 30*time.Second, 50*time.Millisecond,
		"the content pushed during the run is converged without another push")
	require.Eventually(t, func() bool {
		for _, r := range h.runsOf(p) {
			if r.State == bstore.ConvergenceRunRunning {
				return false
			}
		}
		return true
	}, 30*time.Second, 50*time.Millisecond)
	assert.Len(t, h.runsOf(p), 2, "one more view for the two pushes")
}

// A push that lands while no view is open opens its own, and a view that saw
// everything pushed before it ended leaves nothing to reconcile.
func TestPushDuringRun_NothingMoreWhenTheViewSawThePush(t *testing.T) {
	h := newOutageHarness(t)
	p := h.project("seen-push")

	require.NoError(t, h.s.startOnPushRun(pushEvent(p), "push"))
	require.Eventually(t, func() bool {
		runs := h.runsOf(p)
		return len(runs) == 1 && runs[0].State != bstore.ConvergenceRunRunning
	}, 30*time.Second, 50*time.Millisecond)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))

	streams, err := unreadStreams(context.Background(), h.runs, p)
	require.NoError(t, err)
	assert.Empty(t, streams, "the run derived after the push landed: nothing follows it")
	assert.Len(t, h.runsOf(p), 1)
}

// A block whose source moves while its job is translating is not sent to the
// AI service in its old wording, and no translation of the old wording is
// written for it: it stays owed, for the next pass to draft.
func TestStaleSource_MovedMidJobIsNotTranslated(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("moving-source")
	const n = 110 // two chunks of the worker's hundred
	h.addItem(p, "big.json", "Delta", n)

	// The worker reads the item's blocks in the store's order and sends
	// them a hundred at a time, so the last block in that order is in the
	// second chunk.
	stored, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "big.json"})
	require.NoError(t, err)
	require.Len(t, stored, n)
	moved := stored[n-1].Block.SourceText()
	var target int
	_, err = fmt.Sscanf(moved, "Delta sentence number %d", &target)
	require.NoError(t, err)
	rewritten := "Delta wording rewritten " + strconv.Itoa(target)

	var once sync.Once
	var rewrote atomic.Bool
	theOutageFake.onCall(func(text string) {
		if !strings.Contains(text, "Delta") {
			return
		}
		// The first chunk is with the AI service. A push rewrites a block of
		// the second, one the job has read and not sent yet.
		once.Do(func() {
			require.NotContains(t, text, moved)
			require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", "big.json", numberedBlocks("Delta", n, target, rewritten)))
			rewrote.Store(true)
		})
	})

	job := &jobs.TranslationJob{
		ID: id.New(), WorkspaceSlug: "_anon", ProjectID: p, ItemName: "big.json", Stream: "main",
		TargetLocale: "fr", ProviderConfigID: "platform", Model: "demo", Status: jobs.StatusQueued,
	}
	require.NoError(t, h.jobs.CreateJob(ctx, job))
	require.NoError(t, h.s.JobQueue.Enqueue(ctx, job.ID))
	require.Eventually(t, func() bool {
		j, err := h.jobs.GetJob(ctx, job.ID)
		return err == nil && (j.Status == jobs.StatusCompleted || j.Status == jobs.StatusFailed)
	}, 30*time.Second, 50*time.Millisecond)
	require.True(t, rewrote.Load(), "a block moved while the job ran")

	assert.Zero(t, theOutageFake.callsWith(moved), "the old wording is not sent to the AI service")
	assert.Zero(t, h.frenchTargets(p, rewritten), "no translation is written for the moved block")
	assert.Equal(t, n-1, h.frenchTargets(p, "Delta sentence"), "the blocks that did not move are translated")
}

// Two requests for the same item and language while a job for them is queued
// leave one queued job, which carries the newest request.
func TestTranslationJobs_OneQueuedJobPerItemAndLanguage(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("coalesce")
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)

	// A server whose queue no worker reads, so the jobs stay queued.
	s := h.server(jobs.NewChannelQueue(16), nil)
	first, err := s.createTranslationJobs(ctx, proj, "main", []string{"a.json"}, []string{"fr"}, "push-1", "_anon")
	require.NoError(t, err)
	second, err := s.createTranslationJobs(ctx, proj, "main", []string{"a.json"}, []string{"fr"}, "push-2", "_anon")
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.Len(t, second, 1)
	assert.Equal(t, first[0], second[0], "the second request joins the queued job")

	queued := 0
	all, err := h.jobs.ListJobs(ctx, "", nil, 100)
	require.NoError(t, err)
	for _, j := range all {
		if j.ProjectID == p && j.Status == jobs.StatusQueued {
			queued++
			assert.Equal(t, "push-2", j.PushID, "the newest request wins")
		}
	}
	assert.Equal(t, 1, queued)
}

// A job queued for an item and language while another job for them is being
// translated does not run beside it: it waits, and then finds the work done,
// so no block goes to the AI service twice.
func TestTranslationJobs_NoTwoJobsTranslateTheSameItemAtOnce(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("one-at-a-time")
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)

	// A second worker on the same queue, as a second instance runs.
	wctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = jobs.RunWorkerWithDeps(wctx, &jobs.WorkerDeps{
			QueueName: "translation", JobStore: h.jobs, ContentStore: h.cs, Queue: h.s.JobQueue,
			Platform: &jobs.PlatformProviderConfig{Provider: string(outageFakeProvider)},
		})
	}()
	t.Cleanup(func() { cancel(); <-done })

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	theOutageFake.onCall(func(text string) {
		if !strings.Contains(text, "Alpha") {
			return
		}
		first := false
		once.Do(func() { first = true; close(started) })
		if first {
			select {
			case <-release:
			case <-time.After(10 * time.Second):
			}
		}
	})

	firstIDs, err := h.s.createTranslationJobs(ctx, proj, "main", []string{"a.json"}, []string{"fr"}, "push-1", "_anon")
	require.NoError(t, err)
	<-started
	secondIDs, err := h.s.createTranslationJobs(ctx, proj, "main", []string{"a.json"}, []string{"fr"}, "push-2", "_anon")
	require.NoError(t, err)
	require.Len(t, secondIDs, 1)
	assert.NotEqual(t, firstIDs[0], secondIDs[0], "a job being translated is not joined")

	// The second worker has had the second job; it must not translate it yet.
	time.Sleep(time.Second)
	close(release)

	for _, jid := range []string{firstIDs[0], secondIDs[0]} {
		require.Eventually(t, func() bool {
			j, err := h.jobs.GetJob(ctx, jid)
			return err == nil && j.Status == jobs.StatusCompleted
		}, 30*time.Second, 50*time.Millisecond)
	}
	for i := range 3 {
		assert.Equal(t, 1, theOutageFake.callsWith(fmt.Sprintf("Alpha sentence number %d", i)),
			"each block goes to the AI service once")
	}
}

// A canceled run's queued jobs never run: nothing reaches the AI service for
// them once the run has ended.
func TestCanceledRun_QueuedJobsNeverRun(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("canceled")

	// The run's server queues on a queue no worker reads yet, and it is the
	// only server reconciling.
	h.s.convergence.Close(ctx)
	queue := jobs.NewChannelQueue(64)
	s := h.server(queue, nil)
	s.convergence.StartReconciler()
	t.Cleanup(func() { s.convergence.Close(context.Background()) })
	run, started, err := s.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.True(t, started)
	require.Eventually(t, func() bool {
		all, err := h.jobs.ListJobs(ctx, "", nil, 100)
		if err != nil {
			return false
		}
		for _, j := range all {
			if j.ProjectID == p {
				return true
			}
		}
		return false
	}, 30*time.Second, 25*time.Millisecond, "the run queued its jobs")

	cur, err := h.runs.GetRun(ctx, run.ID)
	require.NoError(t, err)
	_, err = s.convergence.Cancel(ctx, cur)
	require.NoError(t, err)
	ended := h.await(run.ID)
	assert.Equal(t, bstore.ConvergenceRunCanceled, ended.State)

	// A worker reads the queue now, after the run ended.
	before := theOutageFake.total()
	wctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = jobs.RunWorkerWithDeps(wctx, &jobs.WorkerDeps{
			QueueName: "translation", JobStore: h.jobs, ContentStore: h.cs, Queue: queue,
			Platform: &jobs.PlatformProviderConfig{Provider: string(outageFakeProvider)},
		})
	}()
	t.Cleanup(func() { cancel(); <-done })

	time.Sleep(2 * time.Second)
	assert.Equal(t, before, theOutageFake.total(), "no job of the canceled run reaches the AI service")
	assert.Zero(t, h.frenchTargets(p, "sentence"))
}

// A cancel stops the run and nothing else: the work the view read stays owed
// and returns to unread, and the next run derives the same items.
func TestCanceledRun_LeavesTheWorkItReadOwed(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("cancel-owed")

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
	h.awaitSettled(p)

	// From here one server drives the runs, on a queue no worker reads yet.
	// The project is manual, so the reconciler drives open views and starts
	// none, and the test starts each run.
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.ConvergePolicy = platstore.ConvergePolicyManual
	require.NoError(t, h.cs.UpdateProject(ctx, proj))
	h.s.convergence.Close(ctx)
	queue := jobs.NewChannelQueue(64)
	s := h.server(queue, nil)
	s.convergence.StartReconciler()
	t.Cleanup(func() { s.convergence.Close(context.Background()) })

	for _, it := range []struct{ name, word string }{{"a.json", "Alpha"}, {"b.json", "Bravo"}} {
		require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", it.name, []*model.Block{
			model.NewBlock(it.word+".0", it.word+" sentence number 0"),
			model.NewBlock(it.word+".1", it.word+" sentence rewritten"),
			model.NewBlock(it.word+".2", it.word+" sentence number 2"),
		}))
	}
	require.NoError(t, h.runs.MarkWork(ctx, p, "main", []bstore.WorkMark{
		{Item: "a.json", Kind: bstore.WorkDraft, Source: true},
		{Item: "b.json", Kind: bstore.WorkDraft, Source: true},
	}))
	jobsBefore := h.jobsOf(p)
	run, started, err := s.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.True(t, started)
	require.Eventually(t, func() bool { return h.jobsOf(p) > jobsBefore },
		30*time.Second, 25*time.Millisecond, "the run queued its jobs")
	cur, err := h.runs.GetRun(ctx, run.ID)
	require.NoError(t, err)
	_, err = s.convergence.Cancel(ctx, cur)
	require.NoError(t, err)
	require.Equal(t, bstore.ConvergenceRunCanceled, h.await(run.ID).State)

	assert.Equal(t, []string{"a.json/", "b.json/"}, h.workLeft(p), "the work the view read stays owed")
	unread, err := h.runs.HasUnreadWork(ctx, p, "main")
	require.NoError(t, err)
	assert.True(t, unread, "and unread, as the view found it")

	// A worker reads the queue, and the next run derives the same two items.
	wctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = jobs.RunWorkerWithDeps(wctx, &jobs.WorkerDeps{
			QueueName: "translation", JobStore: h.jobs, ContentStore: h.cs, Queue: queue,
			Platform: &jobs.PlatformProviderConfig{Provider: string(outageFakeProvider)},
		})
	}()
	t.Cleanup(func() { cancel(); <-done })
	next, started, err := s.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.True(t, started)
	ended := h.await(next.ID)
	require.Equal(t, bstore.ConvergenceRunConverged, ended.State)
	require.Len(t, ended.Standing, 1)
	assert.Equal(t, 6, ended.Standing[0].Units, "the next run derives a.json and b.json")
	assert.Positive(t, theOutageFake.callsWith("Alpha sentence rewritten"))
	assert.Positive(t, theOutageFake.callsWith("Bravo sentence rewritten"))
	h.awaitSettled(p)
}
