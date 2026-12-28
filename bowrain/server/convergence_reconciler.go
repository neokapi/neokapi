package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
)

// mainStream is the stream a project's main line of content lives on.
const mainStream = "main"

// The reconciler (#4398). Every server runs one. It takes the streams with
// work (StreamsWithWork), main first, and works each under the stream's
// lease, so one server works a stream at a time.
//
// Working a stream drives one run view: the stream's open view, or one the
// reconciler opens for marked work. The lease is renewed while the view is
// driven and given up when it ends.
//
// A server that stops leaves its views open and gives up its leases, so
// another server adopts them; a crashed server's leases expire first.

// triggerReconcile is the trigger of a view the reconciler opened for marked
// work.
const triggerReconcile = "reconcile"

// Reconciler pacing. Streams with work are looked for every
// reconcileInterval, and a converge-now nudges the local reconciler at once.
// Marked work counts once it is markSettleAge old, so the push or review that
// marked it opens its own view, with its own trigger, first. A server works
// at most maxStreamsPerServer streams at a time; the others wait for a free
// server.
const (
	reconcileInterval   = 2 * time.Second
	markSettleAge       = time.Second
	maxStreamsPerServer = 4
	streamCandidates    = 50
	// maxDrivePanics is how many drives of one view in a row may panic on
	// this server before it stops the view (stopPanickingView).
	maxDrivePanics = 3
)

// StallDrivePanicked is the stall reason of a view stopped because its
// drive panicked maxDrivePanics times in a row. The wire value is fixed: it
// is carried on run events and persisted on run rows.
const StallDrivePanicked convergence.StallReason = "drive_panicked"

// errServerStopping is the cause of the cancel that ends the views this
// server drives, and its open connections, as it stops. A view ended for this
// cause stays open, for another server to adopt.
var errServerStopping = errors.New("the server is stopping")

// streamKey names a stream of a project.
type streamKey struct{ projectID, stream string }

// StartReconciler starts the reconciler loop. Close stops it.
func (o *convergenceOrchestrator) StartReconciler() {
	if o.server.ConvergenceRunStore == nil || o.stopReconciler != nil {
		return
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	o.stopReconciler = cancel
	o.reconcilerDone = make(chan struct{})
	go func() {
		defer close(o.reconcilerDone)
		ticker := time.NewTicker(o.reconcileEvery)
		defer ticker.Stop()
		for {
			_ = observe.Contain(ctx, "convergence reconcile", func() error {
				o.reconcile(ctx)
				o.summarizeActivity(ctx)
				return nil
			})
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-o.nudges:
			}
		}
	}()
}

// nudge asks the local reconciler to look for work now. It never blocks.
func (o *convergenceOrchestrator) nudge() {
	select {
	case o.nudges <- struct{}{}:
	default:
	}
}

// reconcile takes the free streams with work, in order, while this server
// has room, and works each in its own goroutine.
func (o *convergenceOrchestrator) reconcile(ctx context.Context) {
	store := o.server.ConvergenceRunStore
	if ctx.Err() != nil || o.workingCount() >= maxStreamsPerServer {
		return
	}
	now := time.Now()
	candidates, err := store.StreamsWithWork(ctx, now, now.Add(-o.markSettle), streamCandidates)
	if err != nil {
		slog.WarnContext(ctx, "convergence: listing streams with work failed", "error", err)
		return
	}
	for _, c := range candidates {
		if o.workingCount() >= maxStreamsPerServer {
			return
		}
		key := streamKey{c.ProjectID, c.Stream}
		if o.isWorking(key) {
			continue
		}
		taken, err := store.TakeStream(ctx, c.ProjectID, c.Stream, o.instanceID, time.Now().Add(o.runLease), time.Now())
		if err != nil {
			slog.WarnContext(ctx, "convergence: taking a stream failed", "project", c.ProjectID, "stream", c.Stream, "error", err)
			continue
		}
		if !taken {
			continue
		}
		// The view is opened here, in the order the streams were taken, and
		// driven in its own goroutine.
		view, err := o.viewToWork(ctx, key)
		if err != nil {
			slog.WarnContext(ctx, "convergence: opening a run view failed",
				"project", key.projectID, "stream", key.stream, "error", err)
		}
		if view == nil {
			o.giveUpStream(ctx, key)
			continue
		}
		o.setWorking(key, true)
		o.workers.Go(func() {
			defer o.setWorking(key, false)
			panicked := observe.Contain(ctx, "convergence stream", func() error {
				o.workStream(ctx, view)
				return nil
			}) != nil
			if o.countDrivePanic(view.ID, panicked) >= maxDrivePanics {
				o.stopPanickingView(ctx, view)
			}
			// The stream may have been marked again meanwhile.
			o.giveUpStream(ctx, key)
			// Announced once the lease is given up, so a reader of the
			// stream's state finds it no longer worked.
			o.publishStreamChanged(context.WithoutCancel(ctx), view)
			// A drive that panicked is taken again on the next round, not at
			// once, so a stream that panics every time does not spin.
			if !panicked {
				o.nudge()
			}
		})
	}
}

// countDrivePanic records how a drive of the view ended and returns how many
// drives of it in a row have panicked on this server. A drive that returns
// ends the count.
func (o *convergenceOrchestrator) countDrivePanic(viewID string, panicked bool) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !panicked {
		delete(o.drivePanics, viewID)
		return 0
	}
	o.drivePanics[viewID]++
	return o.drivePanics[viewID]
}

// stopPanickingView ends a view whose drive panicked maxDrivePanics times in
// a row. A panic leaves the view open, and every round would adopt it and
// panic again. The view fails with StallDrivePanicked, and the stream's
// marked work is recorded as read, so the stream opens no view of its own
// until a new mark (a push, a review) or a converge-now starts one.
func (o *convergenceOrchestrator) stopPanickingView(ctx context.Context, view *bstore.ConvergenceRun) {
	ctx = context.WithoutCancel(ctx)
	store := o.server.ConvergenceRunStore
	o.mu.Lock()
	delete(o.drivePanics, view.ID)
	o.mu.Unlock()
	if _, _, err := store.ReadWork(ctx, view.ProjectID, runStream(view.Stream), 0); err != nil {
		slog.WarnContext(ctx, "convergence: recording a stopped view's work as read failed",
			"run", view.ID, "error", err)
	}

	finished := time.Now().UTC()
	view.FinishedAt = &finished
	view.State = bstore.ConvergenceRunFailed
	view.StallReason = StallDrivePanicked
	view.Error = fmt.Sprintf("stopped after %d drives in a row ended in an internal error", maxDrivePanics)
	view.CurrentStage, view.CurrentLocale = "", ""
	payload, _ := json.Marshal(convergence.Event{
		Type: convergence.EventDone, State: view.State, StallReason: view.StallReason,
	})
	if seq, err := store.AppendEvent(ctx, view.ID, payload); err != nil {
		slog.WarnContext(ctx, "convergence: persisting a stopped view's done event failed", "run", view.ID, "error", err)
	} else {
		o.hub.broadcast(view.ID, convergenceFrame{seq: seq, data: payload})
	}
	o.forgetRecycled(view.ID)
	o.takeRunTokens(view.ID)
	if err := store.UpdateRun(ctx, view); err != nil {
		slog.ErrorContext(ctx, "convergence: failed to write a stopped view's run row; it stays open",
			"run", view.ID, "project", view.ProjectID, "error", err)
		return
	}
	observe.ConvergenceRunsTotal.WithLabelValues(view.State).Inc()
	slog.ErrorContext(ctx, "convergence: stopped a view whose drive kept panicking",
		"run", view.ID, "project", view.ProjectID, "stream", view.Stream, "panics", maxDrivePanics)
}

// giveUpStream gives up this server's lease of the stream. The lease is given
// up even when ctx has ended: a stopping server hands its streams over at
// once.
func (o *convergenceOrchestrator) giveUpStream(ctx context.Context, key streamKey) {
	if err := o.server.ConvergenceRunStore.ReleaseStream(context.WithoutCancel(ctx), key.projectID, key.stream, o.instanceID); err != nil {
		slog.WarnContext(ctx, "convergence: giving up a stream's lease failed",
			"project", key.projectID, "stream", key.stream, "error", err)
	}
}

// workStream drives one view of a stream this server holds the lease of,
// renewing the lease while it drives.
func (o *convergenceOrchestrator) workStream(ctx context.Context, view *bstore.ConvergenceRun) {
	key := streamKey{view.ProjectID, runStream(view.Stream)}
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	o.mu.Lock()
	o.cancels[view.ID] = func() { cancel(nil) }
	o.mu.Unlock()

	renewed := make(chan struct{})
	go func() {
		defer close(renewed)
		// A renewal that panics stops the run, so no run goes on without
		// its lease.
		if err := observe.Contain(runCtx, "convergence lease renewal", func() error {
			o.renewWhileWorking(runCtx, key, view.ID, cancel)
			return nil
		}); err != nil {
			cancel(err)
		}
	}()
	o.driveWith(runCtx, view, o.loopFuncs(view))
	cancel(nil)
	<-renewed
}

// loopFuncs builds the server-backed IO a view is driven with: coverage from
// the block store, production through the job queue. A test replaces it
// (funcsFor).
func (o *convergenceOrchestrator) loopFuncs(view *bstore.ConvergenceRun) convergence.LoopFuncs {
	if o.funcsFor != nil {
		return o.funcsFor(view)
	}
	return convergence.LoopFuncs{
		Derive:  o.deriveFunc(view.ProjectID, view.Stream, view.Locales),
		Produce: o.produceFunc(view.ProjectID, view.Stream, view.ID),
	}
}

// viewToWork returns the stream's open view, or opens one when the stream has
// marked work and its project converges on push. Nil means the stream has
// nothing to work after all: another server worked it since it was listed.
func (o *convergenceOrchestrator) viewToWork(ctx context.Context, key streamKey) (*bstore.ConvergenceRun, error) {
	store := o.server.ConvergenceRunStore
	view, err := store.ActiveRun(ctx, key.projectID, key.stream)
	if err != nil || view != nil {
		return view, err
	}
	unread, err := store.HasUnreadWork(ctx, key.projectID, key.stream)
	if err != nil || !unread {
		return nil, err
	}
	if cs := o.server.ContentStore; cs != nil {
		proj, err := cs.GetProject(ctx, key.projectID)
		if err != nil {
			return nil, err
		}
		if !o.server.convergesOnPush(ctx, proj, key.stream) {
			return nil, nil
		}
	}
	view, _, err = o.openView(ctx, key.projectID, key.stream, triggerReconcile, nil)
	return view, err
}

// renewWhileWorking renews the stream's lease and the view until ctx ends. A
// lost lease, or a view canceled elsewhere, stops the drive.
func (o *convergenceOrchestrator) renewWhileWorking(ctx context.Context, key streamKey, viewID string, stop context.CancelCauseFunc) {
	store := o.server.ConvergenceRunStore
	ticker := time.NewTicker(o.leaseRenewEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := time.Now()
		held, err := store.RenewStream(ctx, key.projectID, key.stream, o.instanceID, now.Add(o.runLease))
		if err != nil {
			slog.WarnContext(ctx, "convergence: renewing a stream's lease failed", "project", key.projectID, "stream", key.stream, "error", err)
			continue
		}
		if !held {
			slog.WarnContext(ctx, "convergence: lost a stream's lease; stopping its run", "project", key.projectID, "stream", key.stream, "run", viewID)
			stop(errServerStopping)
			return
		}
		running, err := store.ViewRunning(ctx, viewID)
		if err != nil {
			slog.WarnContext(ctx, "convergence: renewing a run view failed", "run", viewID, "error", err)
			continue
		}
		if !running {
			slog.InfoContext(ctx, "convergence: run ended elsewhere; stopping its loop", "run", viewID)
			stop(nil)
			return
		}
	}
}

// awaitMainDrafts holds a branch's production while the project's main stream
// has drafts waiting in the job queue, so main's drafts reach the AI service
// first. Main never waits. The wait ends with ctx.
func (o *convergenceOrchestrator) awaitMainDrafts(ctx context.Context, projectID, stream string, emit *convergence.Emitter) error {
	if runStream(stream) == mainStream {
		return nil
	}
	queued, ok := o.server.JobStore.(jobs.QueuedDrafts)
	if !ok {
		return nil
	}
	announced := false
	for {
		n, err := queued.QueuedDraftCount(ctx, projectID, mainStream)
		if err != nil {
			slog.WarnContext(ctx, "convergence: reading main's queued drafts failed; queueing the branch's drafts",
				"project", projectID, "stream", stream, "error", err)
			return nil
		}
		if n == 0 {
			return nil
		}
		if !announced {
			emit.Emit(convergence.Event{
				Type:    convergence.EventLog,
				Stage:   convergence.StageAITranslate,
				Message: "Waiting for the main stream's drafts to start before queueing this stream's…",
			})
			announced = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(convergePollInterval):
		}
	}
}

func (o *convergenceOrchestrator) workingCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.working)
}

func (o *convergenceOrchestrator) isWorking(key streamKey) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.working[key]
}

func (o *convergenceOrchestrator) setWorking(key streamKey, on bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if on {
		o.working[key] = true
	} else {
		delete(o.working, key)
	}
}
