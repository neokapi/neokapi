package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/bowrain/analytics"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// This file is the server venue of the convergence loop (strategy
// 2026-07-kapi-up doc 03): it drives the SAME venue-neutral
// core/convergence.Loop the CLI drives, wired with server-backed IO,
// coverage derived from the block store, production via the translation job
// queue. Every emitted convergence.Event is persisted (SSE replay) and fanned
// out live to subscribers. The run entity + REST/SSE live alongside.

// convergenceHub fans out a run's convergence events to live SSE subscribers.
// Each frame carries its persisted sequence so a subscriber that already
// replayed the store can dedupe.
type convergenceHub struct {
	mu      sync.RWMutex
	clients map[string]map[chan convergenceFrame]struct{} // runID → subscribers
}

type convergenceFrame struct {
	seq  int
	data []byte
}

func newConvergenceHub() *convergenceHub {
	return &convergenceHub{clients: make(map[string]map[chan convergenceFrame]struct{})}
}

func (h *convergenceHub) subscribe(runID string) chan convergenceFrame {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan convergenceFrame, 64)
	if h.clients[runID] == nil {
		h.clients[runID] = make(map[chan convergenceFrame]struct{})
	}
	h.clients[runID][ch] = struct{}{}
	return ch
}

func (h *convergenceHub) unsubscribe(runID string, ch chan convergenceFrame) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m, ok := h.clients[runID]; ok {
		delete(m, ch)
		if len(m) == 0 {
			delete(h.clients, runID)
		}
	}
	close(ch)
}

func (h *convergenceHub) broadcast(runID string, frame convergenceFrame) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.clients[runID] {
		select {
		case ch <- frame:
		default: // drop for a slow subscriber; it recovers via store replay
		}
	}
}

// convergenceOrchestrator owns the in-flight server runs: it drives the loop,
// persists + broadcasts events, and tracks cancellation.
type convergenceOrchestrator struct {
	server *Server
	hub    *convergenceHub

	mu      sync.Mutex
	cancels map[string]context.CancelFunc // runID → cancel
	// tokens is the running total of AI tokens the run's translation jobs
	// reported, accumulated per production pass and read once at the terminal
	// state for the run's consumed-credits bucket (grant sizing). Kept in memory
	// rather than on the run row: it is analytics-only, and a replica that did
	// not drive the run has nothing to report anyway.
	tokens map[string]int // runID → AI tokens used
	// drafters holds the runs that have named the provider drafting them, so
	// each run names it once however many passes and locales it drafts.
	drafters map[string]bool // runID → named
	// leftOut holds what each run has said its drafts are written without, so
	// a run says each once.
	leftOut map[string]map[string]bool // runID → reason
	// recycled names each view and language an overlay's production pass
	// has recycled (convergence_overlay.go), freed when the view ends.
	recycled map[recycledKey][]string

	// instanceID names this process on the stream leases it holds. Each
	// orchestrator draws its own, so two tasks, or two tasks of a rolling
	// deploy, never mistake each other's leases for their own.
	instanceID string
	// leaseRenewEvery is how often the process renews the leases of the
	// streams it works, and runLease how long a lease holds before another
	// server may take the stream.
	leaseRenewEvery time.Duration
	runLease        time.Duration
	// markSettle is how old a mark must be before the reconciler takes it.
	markSettle time.Duration
	// fullPassEvery is how long a stream goes without a view that derives
	// the whole of it (convergence_scope.go).
	fullPassEvery time.Duration
	// activityQuiet is how long a stream goes without a view ending before
	// it counts as quiet, and activityCap how old its oldest unsummarized
	// view may get (convergence_activity.go).
	activityQuiet time.Duration
	activityCap   time.Duration

	// estimates counts what a run would do and stores the counts
	// (estimate_stored.go).
	estimates *streamEstimates

	// The reconciler (convergence_reconciler.go). stopReconciler ends its
	// loop and the views it drives, and reconcilerDone closes when the loop
	// has ended; both are nil until StartReconciler. working holds the
	// streams this server works, workers counts their goroutines, and nudges
	// wakes the loop.
	reconcileEvery time.Duration
	stopReconciler context.CancelCauseFunc
	reconcilerDone chan struct{}
	nudges         chan struct{}
	working        map[streamKey]bool
	workers        sync.WaitGroup
	// drivePanics counts, by view, the drives in a row this server ended in
	// a panic (convergence_reconciler.go). Guarded by mu.
	drivePanics map[string]int
	// funcsFor, when set, gives the IO the reconciler drives a view with in
	// place of the block store and job queue (loopFuncs). Tests set it.
	funcsFor func(*bstore.ConvergenceRun) convergence.LoopFuncs

	// outage drives the platform's AI outage and the release of held work:
	// the operator alert, the recovery probe, the paced release of the work
	// the outage held, and the recheck of credits and quota
	// (convergence_outage.go, convergence_holds.go). stopOutage and outageDone
	// are nil until StartHoldMonitor.
	outage     outageSettings
	stopOutage context.CancelFunc
	outageDone chan struct{}
}

// The stream lease: a process renews the lease of every stream it works each
// streamLeaseRenewEvery, and a lease not renewed for streamLeaseTTL may be taken
// by another server. The lease spans several renewals, so one slow database
// round trip does not cost a live run.
const (
	streamLeaseRenewEvery = 20 * time.Second
	streamLeaseTTL        = 90 * time.Second
)

// runStream normalizes a run's stream scope: an empty stream is main.
func runStream(stream string) string { return bstore.RunStream(stream) }

func newConvergenceOrchestrator(s *Server) *convergenceOrchestrator {
	o := &convergenceOrchestrator{
		server:   s,
		hub:      newConvergenceHub(),
		cancels:  map[string]context.CancelFunc{},
		tokens:   map[string]int{},
		drafters: map[string]bool{},
		leftOut:  map[string]map[string]bool{},
		recycled: map[recycledKey][]string{},

		instanceID:      id.New(),
		leaseRenewEvery: streamLeaseRenewEvery,
		runLease:        streamLeaseTTL,
		markSettle:      markSettleAge,
		fullPassEvery:   fullPassEvery,
		activityQuiet:   activityQuietAfter,
		activityCap:     activityCap,
		reconcileEvery:  reconcileInterval,
		nudges:          make(chan struct{}, 1),
		working:         map[streamKey]bool{},
		drivePanics:     map[string]int{},
		outage:          defaultOutageSettings(),
	}
	o.estimates = newStreamEstimates(o)
	return o
}

// addRunTokens accumulates one production pass's reported AI token usage onto
// the run. Called once per pass/locale as the pass returns.
func (o *convergenceOrchestrator) addRunTokens(runID string, tokens int) {
	if runID == "" || tokens <= 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.tokens[runID] += tokens
}

// takeRunTokens reads and clears a run's accumulated AI token usage, called
// once, at the terminal state, so the map never grows past the in-flight runs.
// It also forgets whether the run named its drafting provider, and what it said
// its drafts leave out.
func (o *convergenceOrchestrator) takeRunTokens(runID string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := o.tokens[runID]
	delete(o.tokens, runID)
	delete(o.drafters, runID)
	delete(o.leftOut, runID)
	return n
}

// firstDraft reports whether a run is queueing its first drafts, marking it so
// the next call for the same run reports false.
func (o *convergenceOrchestrator) firstDraft(runID string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.drafters[runID] {
		return false
	}
	o.drafters[runID] = true
	return true
}

// sayLeftOut says in a run's log what the drafts of its jobs are written
// without. Every job at the same binding meets the same missing voice, so the
// run and the service log get one line for each reason and not one for each job.
func (o *convergenceOrchestrator) sayLeftOut(ctx context.Context, projectID, stream, runID string, pass int, jobList []*jobs.TranslationJob, emit *convergence.Emitter) {
	for _, j := range jobList {
		for _, why := range j.LeftOut {
			if !o.firstLeftOut(runID, why) {
				continue
			}
			slog.WarnContext(ctx, "convergence: drafts are written without a part of their context",
				"project", projectID, "stream", stream, "run", runID, "left_out", why)
			emit.Emit(convergence.Event{
				Type:    convergence.EventLog,
				Stage:   convergence.StageAITranslate,
				Pass:    pass,
				Message: jobs.LeftOutLine(why),
			})
		}
	}
}

// firstLeftOut reports whether a run has yet to say why, marking it said.
func (o *convergenceOrchestrator) firstLeftOut(runID, why string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.leftOut[runID][why] {
		return false
	}
	if o.leftOut[runID] == nil {
		o.leftOut[runID] = map[string]bool{}
	}
	o.leftOut[runID][why] = true
	return true
}

// convergePollInterval is how often the orchestrator polls the job queue for a
// locale's translation-job completion.
const convergePollInterval = 750 * time.Millisecond

// convergeOnPushGroup is the durable consumer-group name for the on-push
// convergence triggers. Stable by design: on the Redis bus the group's resume
// position is keyed by this name, so renaming it discards the acknowledged
// position and re-creates the group at the current stream head.
const convergeOnPushGroup = "convergence-onpush"

// subscribeConvergeOnPush starts runs after completed pushes for on-push projects.
// Manual projects run only on demand.
//
// A durable consumer group preserves its acknowledged position across restarts
// and assigns each event to one instance. Each event starts at most one run: the
// start is claimed by event id, so a redelivery after the run has ended starts
// no second one (whose completion would deliver to the forge again). A stream
// has one open view, so two events that race join the same one.
func (s *Server) subscribeConvergeOnPush() {
	if s.EventBus == nil || s.convergence == nil {
		return
	}
	// One group subscription dispatching on event type: a group handler
	// receives every event (no bus-side type filter, the same shape as the
	// audit/notifications/automations group consumers). Two SubscribeGroup
	// calls with the same name would be competing consumers splitting the
	// stream between them, not two filtered feeds.
	//
	// Everything the start can fail at is logged and re-derivable: a run that
	// could not start over already-converged state would find nothing pending
	// anyway. The one failure returned is a claim that could not be taken, so
	// the event is delivered again with no run started.
	s.EventBus.SubscribeGroup(convergeOnPushGroup, func(ev platev.Event) error {
		switch ev.Type {
		case platev.EventPushCompleted:
			// A completed push starts a run for on-push projects.
			return s.startOnPushRun(ev, "push")
		case platev.EventPreviewPushed:
			// A preview marks the overlay's work like a push. The
			// reconciler recycles and checks it, and drafts none of it
			// (convergence_overlay.go).
			return s.startOnPushRun(ev, "preview")
		case platev.EventTermsChanged:
			// A terms change marks the items it reaches for a recheck
			// (convergence_context.go).
			return s.markTermsReach(ev)
		case platev.EventRecipeChanged:
			// A target language added marks its work on every stream
			// (convergence_marks.go); a changed voice binding or term
			// rules also mark a recheck.
			if err := s.markAddedLanguages(ev); err != nil {
				return err
			}
			if slices.ContainsFunc(platev.ParseRecipeChange(ev.Data).Settings, func(ch platev.SettingChange) bool {
				return ch.Name == venue.SettingTranslateAfter
			}) {
				// Another level may ask less of the source.
				if err := s.releaseSourceHolds(ev); err != nil {
					return err
				}
			}
			if changesVoice(ev) {
				return s.markVoiceReach(ev)
			}
			return nil
		case platev.EventSourceApprovalAccepted:
			// Settled source releases the work held on it
			// (convergence_holds.go).
			return s.releaseSourceHolds(ev)
		}
		if changesVoice(ev) {
			// A voice, rule or decision change marks the workspace's
			// streams for a recheck (convergence_voice.go).
			return s.markVoiceReach(ev)
		}
		return nil
	})
}

// startOnPushRun starts a convergence run for the event's project when its
// policy is on-push, once per event id. Shared by the push-completed and
// new-locale triggers. The files of a first import wait for a person, so its
// event marks and starts nothing. The error is the claim's.
func (s *Server) startOnPushRun(ev platev.Event, trigger string) error {
	// Receipt + every exit reason logged: a silently dropped push event is
	// indistinguishable from a bus delivery failure without these lines.
	slog.Info("convergence: push event received",
		"project", ev.ProjectID, "source", ev.Source, "trigger", trigger)
	if ev.ProjectID == "" || s.ContentStore == nil || s.convergence == nil {
		slog.Warn("convergence: on-push skipped",
			"reason", "missing project id or orchestrator wiring", "project", ev.ProjectID)
		return nil
	}
	if ev.Data[jobs.DataFirstImport] == "true" {
		slog.Info("convergence: on-push skipped",
			"reason", "the files of a first import wait for a person", "project", ev.ProjectID)
		s.convergence.estimates.refresh(ev.ProjectID, ev.Data["stream"])
		return nil
	}
	// Event-bus callback: a run is the project's own clock and must outlive
	// the request that published the event, so no request context applies.
	ctx := context.Background()
	proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
	if err != nil {
		slog.Warn("convergence: on-push skipped",
			"reason", "project lookup failed", "project", ev.ProjectID, "error", err)
		return nil
	}
	if !s.convergesOnPush(ctx, proj, ev.Data["stream"]) {
		slog.Info("convergence: on-push skipped",
			"reason", "policy is manual", "project", ev.ProjectID, "policy", proj.ConvergePolicy)
		// A manual project starts no run, but the push still marks the
		// items it changed: the next run a member starts derives those
		// items alone and clears their rows, rather than the whole stream.
		// The reconciler takes only streams of projects that converge on
		// push, so the marks start nothing.
		return s.actOnce(convergeOnPushGroup, ev, func() error {
			s.convergence.markWork(ctx, ev.ProjectID, ev.Data["stream"], pushWork(ev.Data)...)
			return nil
		})
	}
	// The push event names the stream its content landed on; the run it
	// triggers derives and produces on that same stream.
	return s.actOnce(convergeOnPushGroup, ev, func() error {
		// Marked before the start: an open view is joined, and a mark its
		// derive has not read makes the reconciler take the stream again.
		s.convergence.markWork(ctx, ev.ProjectID, ev.Data["stream"], pushWork(ev.Data)...)
		_, _, err := s.convergence.StartRun(ctx, ev.ProjectID, ev.Data["stream"], trigger, nil)
		if err != nil {
			slog.Warn("convergence: on-push start failed", "project", ev.ProjectID, "error", err)
		}
		return event.ClassError("start_run", err)
	})
}

// Close stops the reconciler, the hold monitor and the counts of the
// estimates. The views this server
// drives stay open and their leases are given up, so another server adopts
// them at once. It waits for the drives to end until ctx ends.
func (o *convergenceOrchestrator) Close(ctx context.Context) {
	o.estimates.close(ctx)
	if o.stopOutage != nil {
		o.stopOutage()
		<-o.outageDone
	}
	if o.stopReconciler == nil {
		return
	}
	o.stopReconciler(errServerStopping)
	<-o.reconcilerDone
	drained := make(chan struct{})
	go func() {
		o.workers.Wait()
		close(drained)
	}()
	select {
	case <-drained:
	case <-ctx.Done():
		slog.Warn("convergence: the server stopped before its runs did; their leases expire instead")
	}
}

// StartRun opens a run view of one stream of a project, a converge-now, or
// returns the stream's open view. An empty stream means main. The reconciler
// takes the stream and drives the view, ahead of streams that only have
// marked work. The returned bool reports whether a NEW view was opened
// (false when an open one was returned, so the handler can answer 200 vs
// 201).
func (o *convergenceOrchestrator) StartRun(ctx context.Context, projectID, stream, trigger string, locales []string) (*bstore.ConvergenceRun, bool, error) {
	run, opened, err := o.openView(ctx, projectID, stream, trigger, locales)
	if err == nil {
		o.nudge()
	}
	return run, opened, err
}

// openView opens a run view of the stream, or returns the open one. One view
// is open per stream: the partial unique index on running runs refuses a
// second, and the loser returns the winner's.
func (o *convergenceOrchestrator) openView(ctx context.Context, projectID, stream, trigger string, locales []string) (*bstore.ConvergenceRun, bool, error) {
	store := o.server.ConvergenceRunStore
	if store == nil {
		return nil, false, errors.New("convergence runs not configured")
	}
	stream = runStream(stream)
	if active, err := store.ActiveRun(ctx, projectID, stream); err != nil {
		return nil, false, err
	} else if active != nil {
		return active, false, nil
	}
	run := &bstore.ConvergenceRun{
		ProjectID: projectID, Stream: stream, Trigger: trigger, State: bstore.ConvergenceRunRunning,
		Locales: locales,
	}
	if err := store.CreateRunGuarded(ctx, run); err != nil {
		if errors.Is(err, bstore.ErrActiveRunExists) {
			if active, aerr := store.ActiveRun(ctx, projectID, stream); aerr == nil && active != nil {
				return active, false, nil
			}
		}
		return nil, false, err
	}
	o.trackRunStarted(ctx, run)
	o.publishStreamChanged(ctx, run)
	return run, true, nil
}

// Cancel stops a run. It signals the in-process loop when this server drives
// the view, and otherwise persists the canceled state on the view when it is
// still running. The server that drives the view reads that state when it
// next renews the stream's lease, and stops its loop. The bool reports
// whether a live loop was signaled.
func (o *convergenceOrchestrator) Cancel(ctx context.Context, run *bstore.ConvergenceRun) (bool, error) {
	o.mu.Lock()
	cancel := o.cancels[run.ID]
	o.mu.Unlock()
	if cancel != nil {
		cancel() // the driving goroutine records the canceled terminal state
		return true, nil
	}
	// No local loop: persist the terminal state directly if still running.
	if run.State == bstore.ConvergenceRunRunning && o.server.ConvergenceRunStore != nil {
		run.State = bstore.ConvergenceRunCanceled
		run.Error = "canceled"
		finished := time.Now().UTC()
		run.FinishedAt = &finished
		if err := o.server.ConvergenceRunStore.UpdateRun(ctx, run); err != nil {
			return false, err
		}
		o.publishStreamChanged(ctx, run)
	}
	return false, nil
}

// pushApplyPollInterval and pushApplyWaitLimit bound how long a run waits for
// the project's in-flight pushes before it settles source.
var (
	pushApplyPollInterval = 2 * time.Second
	pushApplyWaitLimit    = 15 * time.Minute
)

// awaitPushApplies holds a run until no sync push for its project's stream is
// queued or being applied. Settlement reads every block and writes back the
// ones whose status moved, so a run that settles while a push is applying reads
// blocks that push is about to change or remove. A client confirms a push for a
// few seconds and then may start a run, and a large push applies for longer, so
// the ordering is kept here rather than left to the client's timing. The wait
// ends at pushApplyWaitLimit, so a push job left queued by a stopped worker
// delays a run rather than holding it for good, and it ends with the run.
func (o *convergenceOrchestrator) awaitPushApplies(ctx context.Context, run *bstore.ConvergenceRun, emit *convergence.Emitter) {
	js := o.server.JobStore
	if js == nil {
		return
	}
	deadline := time.Now().Add(pushApplyWaitLimit)
	announced := false
	for {
		n, err := js.CountActivePushApplies(ctx, run.ProjectID, run.Stream)
		if err != nil {
			slog.WarnContext(ctx, "convergence: could not read in-flight pushes; settling source without waiting",
				"run", run.ID, "error", err)
			return
		}
		if n == 0 {
			return
		}
		if !announced {
			emit.Emit(convergence.Event{
				Type:    convergence.EventLog,
				Stage:   convergence.StageSettleSource,
				Message: "Waiting for pushes still applying to this project before settling source…",
			})
			announced = true
		}
		if time.Now().After(deadline) {
			slog.WarnContext(ctx, "convergence: pushes still applying after the wait limit; settling source now",
				"run", run.ID, "pushes", n)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pushApplyPollInterval):
		}
	}
}

// runSettleSource is the server run's source-first phase (epic 019): it settles
// the source once at the start of a run, before any target locale is produced,
// stamps each source block's source status, and reports how many blocks remain
// below the translate_after level. It emits a settle_source stage event so a surface can show the
// run "settling your source" and records the blocked-on-source count on the run
// row so the UI can render "N segments need source review" without a second
// round-trip. A settlement error does not fail the run. The hold still stands
// (platstore.SourceReady): the run drafts the texts that were settled at the
// wording they have now, and holds every other until a later run settles it.
//
// A view settles the items it derives (items), or the whole stream (all).
func (o *convergenceOrchestrator) runSettleSource(ctx context.Context, run *bstore.ConvergenceRun, emit *convergence.Emitter, items []string, all bool) settleResult {
	if !all && len(items) == 0 {
		return settleResult{Level: model.TranslateAfterNone}
	}
	// Announce the phase BEFORE the work: first-run settlement over a large
	// corpus reads and rewrites every source block, which can take tens of
	// minutes, and a run whose current_stage stays empty for that long is
	// indistinguishable from a dead one. The level is resolved up front only to
	// keep an opted-out project event-free.
	if cs := o.server.ContentStore; cs != nil && all {
		if proj, perr := cs.GetProject(ctx, run.ProjectID); perr == nil && translateAfterFor(proj) != model.TranslateAfterNone {
			emit.Emit(convergence.Event{
				Type:    convergence.EventLog,
				Stage:   convergence.StageSettleSource,
				Message: "Settling source (first run over a large corpus reads and re-stamps every block, so this can take a while)…",
			})
		}
	}
	settleStart := time.Now()
	var (
		res settleResult
		err error
	)
	if all {
		res, err = o.settleSource(ctx, run.ProjectID, run.Stream)
	} else {
		res, err = o.settleItems(ctx, run.ProjectID, run.Stream, items)
	}
	if d := time.Since(settleStart); d > 30*time.Second {
		slog.Info("convergence: source settlement finished", "run", run.ID, "duration", d.Round(time.Second),
			"total", res.Total, "settled", res.Settled, "blocked", res.BlockedOnSource)
	}
	if err != nil {
		slog.Warn("convergence: source settlement failed; the run holds every text not settled at its present wording", "run", run.ID, "error", err)
		emit.Emit(convergence.Event{
			Type:    convergence.EventLog,
			Stage:   convergence.StageSettleSource,
			Message: "The source texts could not be checked, so this run translates only the ones that were checked before and have not changed since.",
		})
		return settleResult{Level: model.TranslateAfterNone}
	}
	if res.Level == model.TranslateAfterNone {
		return res // opt-out: no settle event, no hold
	}
	message := fmt.Sprintf("Settled source: %d block(s) checked, %d below translate_after %q.",
		res.Total, res.BlockedOnSource, res.Level)
	if all {
		run.BlockedOnSource = res.BlockedOnSource
	} else {
		// A view settles the items it derives as it reads them.
		run.BlockedOnSource += res.BlockedOnSource
		message = fmt.Sprintf("Settled the source of %d item(s) in this run, not the whole project: %d block(s) checked, %d below translate_after %q.",
			len(items), res.Total, res.BlockedOnSource, res.Level)
	}
	emit.Emit(convergence.Event{
		Type:            convergence.EventLog,
		Stage:           convergence.StageSettleSource,
		SettledSource:   res.Settled,
		BlockedOnSource: res.BlockedOnSource,
		Message:         message,
	})
	return res
}

// driveWith runs the venue-neutral loop for one run to completion with the
// given IO, persisting and broadcasting every event, then records the terminal
// state. The LoopFuncs are a parameter so the orchestrator's run lifecycle
// (event persistence, SSE fan-out, state transitions, park→review) is testable
// against an in-memory model without the full block store + job queue.
func (o *convergenceOrchestrator) driveWith(ctx context.Context, run *bstore.ConvergenceRun, funcs convergence.LoopFuncs) {
	// A convergence run has no HTTP request ID, but the run ID is the handle the
	// user sees (it is in the run URL). Seed it as the correlation ID so every
	// *Context log line during this run, and any Sentry event, carries
	// request_id=<run.ID>, unifying the background-run and per-request ID spaces.
	ctx = observe.WithRequestID(ctx, run.ID)

	s := o.server
	store := s.ConvergenceRunStore
	defer func() {
		o.mu.Lock()
		delete(o.cancels, run.ID)
		o.mu.Unlock()
	}()

	standing := convergence.NewStanding()
	before := o.foldEvents(ctx, run.ID, standing)
	passesBefore := standing.Passes()
	emit := convergence.NewEmitter(func(ev convergence.Event) {
		standing.Observe(ev)
		// Track the run's live loop position (theme D): the stage the event was
		// emitted from, the locale being produced, and a heartbeat. last_activity
		// advances on every event so a frozen value while jobs are still awaited
		// reads as stalled, not merely slow.
		if ev.Stage != "" {
			run.CurrentStage = ev.Stage
		}
		if ev.Locale != "" {
			run.CurrentLocale = ev.Locale
		}
		now := time.Now().UTC()
		run.LastActivity = &now
		payload, _ := json.Marshal(ev)
		seq, err := store.AppendEvent(context.WithoutCancel(ctx), run.ID, payload)
		if err != nil {
			// The persisted log is the source of truth for SSE replay. If the
			// event didn't persist, do NOT broadcast a frame{seq:0}, every
			// subscriber's dedupe would drop it and it would be absent from
			// replay too (F4). Subscribers heal from the store on the next
			// reconcile tick once persistence recovers.
			slog.Warn("convergence: persist event failed", "run", run.ID, "error", err)
			return
		}
		o.hub.broadcast(run.ID, convergenceFrame{seq: seq, data: payload})
		// Persist the run-row rollup at pass boundaries (cheap, keeps ListRuns
		// current without a write per unit_progress).
		// The loop-position columns ride the same boundary write.
		if ev.Type == convergence.EventPassDone || ev.Type == convergence.EventLocaleDone {
			run.Passes = standing.Passes()
			run.FailingChecks = standing.FailingChecks()
			run.Standing = standing.Locales()
			_ = store.UpdateRun(context.WithoutCancel(ctx), run)
		}
	})

	// The view derives the items its stream's needs-work rows name, or the
	// whole stream (convergence_scope.go). The derive and production read
	// that from ctx.
	vw := o.newViewWork(ctx, run.ProjectID, run.Stream)
	ctx = withViewWork(ctx, vw)

	// Source-first phase (epic 019): settle the source before any target
	// locale is produced, stamp each block's source status, and record how many
	// blocks are held below the translate_after level. The hold itself is enforced per block in
	// produceFunc (a partially-ready item translates only its ready blocks) and
	// terminates the run with source_not_ready when a locale has nothing
	// producible. Settlement is a no-op when the block store is absent (the
	// in-memory driveWith tests) or the level is `none`.
	o.awaitPushApplies(ctx, run, emit)
	items, all := vw.read(ctx)
	o.runSettleSource(ctx, run, emit, items, all)
	o.adoptJobs(ctx, run, before, vw, emit)

	// Each derive reads every mark made before it began, and settles the
	// source of the items it adds. The first one ends the pass another server
	// left open.
	derive := funcs.Derive
	funcs.Derive = func(ctx context.Context) (convergence.PassState, error) {
		items, all := vw.read(ctx)
		o.runSettleSource(ctx, run, emit, items, all)
		state, err := derive(ctx)
		if open := openPass(before); err == nil && open != nil {
			o.endPass(ctx, run, open, state, emit)
		}
		return state, err
	}

	res, loopErr := convergence.Loop(ctx, convergence.LoopOptions{
		UntilGate:    true,
		PassesBefore: passesBefore,
		MaxPasses:    5,
		Jobs:         4, // per-pass locale concurrency
	}, funcs, emit)

	// A server that stops, or lost the stream's lease, leaves the view open
	// for the server that takes the stream next. That server derives the
	// work again and continues the run's events and jobs
	// (convergence_adopted.go), so the work this one read stays read and
	// nothing is announced.
	if errors.Is(context.Cause(ctx), errServerStopping) {
		run.Passes = standing.Passes()
		run.FailingChecks = standing.FailingChecks()
		run.Standing = standing.Locales()
		if err := store.UpdateRun(context.WithoutCancel(ctx), run); err != nil {
			slog.WarnContext(ctx, "convergence: recording a run left for another server failed", "run", run.ID, "error", err)
		}
		slog.InfoContext(ctx, "convergence: left the run open for another server", "run", run.ID)
		return
	}

	// Terminal state.
	finished := time.Now().UTC()
	run.FinishedAt = &finished
	run.Passes = res.Passes
	run.FailingChecks = standing.FailingChecks()

	// The error field carries the cause the CLI prints for a failed/canceled
	// run (cancellation surfaces as a loop error too, so it is checked first and
	// gets a clean message rather than "context canceled").
	//
	// A typed stall (e.g. a credit refusal) is not a hard failure. The loop
	// returns it as an error because Produce could not advance, but the run
	// parks with a machine-readable stall_reason and a message. Work so far is
	// saved, and the app can offer the next action (buy credits, add a key).
	// So the stall sentinel is matched before the generic failed branch.
	run.StallReason = convergence.StallNone
	var stall *stallError
	switch {
	case ctx.Err() != nil:
		run.State = bstore.ConvergenceRunCanceled
		run.Error = "canceled"
	case loopErr != nil && errors.As(loopErr, &stall) && stall.failed:
		run.State = bstore.ConvergenceRunFailed
		run.StallReason = stall.reason
		run.Error = stall.message
		slog.WarnContext(ctx, "convergence: run stopped", "run", run.ID, "stall_reason", stall.reason)
	case loopErr != nil && errors.As(loopErr, &stall):
		// A gate that held the run's work (the AI outage, credits, quota)
		// parks it too: the held work waits in the needs-work set, and its
		// release starts the stream's next run (convergence_holds.go).
		run.State = bstore.ConvergenceRunParked
		run.StallReason = stall.reason
		run.Error = stall.message
		slog.InfoContext(ctx, "convergence: run parked on stall", "run", run.ID, "stall_reason", stall.reason)
		if stall.reason == StallAIUnavailable {
			o.recordOutageHold(context.WithoutCancel(ctx), run.ProjectID, run.Stream, stall.cause)
		}
	case loopErr != nil:
		run.State = bstore.ConvergenceRunFailed
		run.Error = loopErr.Error()
		slog.WarnContext(ctx, "convergence: run failed", "run", run.ID, "error", loopErr)
	case len(res.Final.Pending) > 0:
		run.State = bstore.ConvergenceRunParked
		run.StallReason = parkedStallReason(res.Final)
		// An overlay whose recycling filled nothing new stops here, before
		// the pass that would hold its work: what it owes waits the same.
		if run.StallReason == convergence.StallNoProgress &&
			o.holdRecycled(context.WithoutCancel(ctx), run.ProjectID, run.Stream, run.ID) {
			run.StallReason = StallDraftingOff
			run.Error = errStallDraftingOff.message
		}
		// A run that stopped making progress with items left to a person
		// waits on that person.
		if run.StallReason == convergence.StallNoProgress &&
			o.streamNeedsPerson(context.WithoutCancel(ctx), run.ProjectID, run.Stream) {
			run.StallReason = StallNeedsPerson
		}
	default:
		run.State = bstore.ConvergenceRunConverged
		// A view of some items does not see the work the stream holds for
		// a gate, so the stream has not converged while any is held: the
		// view parks with the hold's reason, and its release starts the
		// stream's next run. A view that left out the files of a first
		// import parks too: a person starts their translation.
		reason := ""
		if !wholeOrNil(vw) {
			reason = o.streamHoldReason(context.WithoutCancel(ctx), run.ProjectID, run.Stream)
		}
		if reason == "" && vw.leftOut() {
			reason = StallFirstImport
		}
		if reason != "" {
			run.State = bstore.ConvergenceRunParked
			run.StallReason = reason
			run.Error = holdMessage(reason)
		}
	}

	// Record the terminal outcome for the core product loop. run.State is a
	// bounded wire value (converged|parked|failed|canceled), safe as a label.
	observe.ConvergenceRunsTotal.WithLabelValues(run.State).Inc()

	// A terminal run has stopped moving; freeze the loop position so the row does
	// not read as "producing ai_translate" after it finished.
	run.CurrentStage = ""
	run.CurrentLocale = ""

	// Emit the terminal done event (venue policy, after the loop) so every
	// subscriber sees the same closing frame the CLI venue emits. State carries
	// the REAL outcome, converged | parked | canceled | failed, so a caller
	// never mistakes a failed/canceled run for parked work and exits 0 (F2); the
	// stall_reason rides the same frame so the UI can label WHY a parked run
	// stopped without a second round-trip. The store's state strings are exactly
	// the core/convergence.Run* wire values. Emit BEFORE the final row write so
	// the done event settles the per-locale standing (parked locales) into the
	// snapshot the run records.
	emit.Emit(convergence.Event{
		Type: convergence.EventDone, State: run.State, StallReason: run.StallReason,
		BlockedOnSource: run.BlockedOnSource,
	})

	// What the view recycled on an overlay is freed before the row moves out
	// of "running", so a reader that sees the view end sees it freed.
	o.forgetRecycled(run.ID)

	// A canceled view answered nothing: the work it read is unread again before
	// the run ends, so a reader that sees the end sees the work, and a server
	// that stops here leaves the view open and the work owed.
	canceled := run.State == bstore.ConvergenceRunCanceled
	if canceled {
		vw.finish(context.WithoutCancel(ctx), true)
	}

	run.Standing = standing.Locales()
	// The last write the run makes, and the one that moves it out of "running".
	// Losing it leaves the view open, and the reconciler drives it again.
	if err := store.UpdateRun(context.WithoutCancel(ctx), run); err != nil {
		slog.ErrorContext(ctx, "convergence: failed to write the final run row; the run may stay marked running",
			"run", run.ID, "project", run.ProjectID, "state", run.State, "error", err)
	}

	// What the view did reaches the review tasks, the review plan, the ship
	// gates, delivery, the feed and analytics as the stream's activity
	// events, once per quiet period (convergence_activity.go,
	// convergence_consumers.go).
	outageHeld := run.StallReason == StallAIUnavailable

	// The view answered the work its last derive found current. Work still
	// owed stays for the stream's next view, and a mark made after the last
	// derive stays unread, so the reconciler takes the stream again for it.
	// Held work stays for its release.
	var cleared []bstore.WorkRow
	if !canceled {
		cleared = vw.finish(context.WithoutCancel(ctx), false)
	}
	tokens := o.takeRunTokens(run.ID) // read once, terminal state: also frees the entry
	o.estimates.refresh(run.ProjectID, run.Stream)

	// A run whose work the platform's AI outage held announces nothing:
	// announcing it would put the platform's outage in the workspace's
	// activity feed and deliveries. The run its release starts announces its
	// outcome.
	if outageHeld {
		return
	}

	// The stream's activity: the reconciler summarizes it when the stream
	// goes quiet (convergence_activity.go).
	o.recordViewActivity(context.WithoutCancel(ctx), run, vw, cleared, standing, tokens)
}

// deriveFunc builds the server venue's Derive: coverage from the block store,
// gated on full block coverage and the project's bound checks, as the local
// venue does. A locale reaches its gate only when every translatable block has
// a target and none fails the checks.
//
// A target counts only while it translates the block's current source and
// nobody has turned it down. A stale unit the platform has not drafted against the current
// source is withheld, as AddStale does locally (host/coverage.go), so a source
// change gives the run work. A stale unit already drafted counts as produced:
// its re-review is a person's work, and it keeps the ship state pending
// without keeping the run producing.
//
// A rejection is withheld from the same mark and counted apart
// (DecisionBasisTally.RejectedOwed). It clears the draft mark, which buys the
// unit one more draft; a second rejection owes a second draft.
//
// The files of a first import that wait for a person are in none of the
// numbers, so the run neither checks nor drafts them.
func (o *convergenceOrchestrator) deriveFunc(projectID, stream string, localeFilter []string) func(context.Context) (convergence.PassState, error) {
	s := o.server
	filter := map[string]bool{}
	for _, l := range localeFilter {
		filter[l] = true
	}
	return func(ctx context.Context) (convergence.PassState, error) {
		proj, err := s.ContentStore.GetProject(ctx, projectID)
		if err != nil {
			return convergence.PassState{}, fmt.Errorf("load project: %w", err)
		}
		// No configured target languages is a configuration hold, never "up to
		// date": with zero locales the loop below would derive zero pending and
		// the run would read converged over any amount of untranslated source.
		// The typed stall parks the run with a machine-readable reason + the
		// same message the local venue refuses with, so the UI can say "add a
		// target language" instead of a false green (mirrors host/converge.go).
		if len(proj.TargetLanguages) == 0 {
			return convergence.PassState{}, errStallNoTargetLocales
		}
		stats, err := editorGetDashboardStats(ctx, s.ContentStore, proj, runStream(stream))
		if err != nil {
			return convergence.PassState{}, fmt.Errorf("derive coverage: %w", err)
		}
		// Read after the numbers: an import records a new file before it
		// stores it, so every new file in the numbers is in the set.
		waiting, err := o.firstImportItems(ctx, projectID, stream)
		if err != nil {
			return convergence.PassState{}, err
		}

		// The locales this derive is answering for.
		var locales []model.LocaleID
		allLocales := true
		for _, loc := range proj.TargetLanguages {
			if len(filter) == 0 || filter[string(loc)] {
				locales = append(locales, loc)
			} else {
				allLocales = false
			}
		}

		// Coverage first, and only for the locales the dashboard stats cannot
		// answer for. The stats are ITEM-scoped (GetBlockStats scopes its block
		// query to the stream's item rows), so blocks ingested without item
		// bookkeeping, the historical connector-fetch path stored blocks
		// item-less, are invisible to them and the locale would false-read as
		// at-gate ("Up to date") over real pending work. The block store is the
		// truth for pending-work derivation: a translatable block lacking a
		// target for a CONFIGURED locale is pending, item rows or not.
		var needCoverage []model.LocaleID
		hasItems := stats.TranslatableBlocks > 0
		if !hasItems {
			needCoverage = locales
		}
		coverage, err := blockCoverage(ctx, s.ContentStore, projectID, runStream(stream), needCoverage, waiting)
		if err != nil {
			return convergence.PassState{}, fmt.Errorf("load blocks for coverage: %w", err)
		}

		// The ledger's grading of every recorded basis against the current
		// source, per locale: the units still owed a draft come off the
		// produced count below.
		collByItem := make(map[string]string, len(stats.ItemStats))
		for _, it := range stats.ItemStats {
			collByItem[it.ItemName] = it.CollectionID
		}
		basis, err := tallyDecisionBasis(ctx, s.ContentStore, projectID, runStream(stream), collByItem)
		if err != nil {
			return convergence.PassState{}, fmt.Errorf("grade decision basis: %w", err)
		}

		// The items whose drafts kept leaving them owing work need a person.
		// Their shortfall still counts, so the language reports what it
		// lacks, but their targets are a person's to check.
		checks := o.newDerivePointChecks(ctx, proj, stream)
		needsPerson := o.needsPerson(ctx, projectID, stream, stats, basis)

		stats, basis = withoutItems(stats, basis, waiting)
		byLocale := map[string]platstore.LocaleTranslationStats{}
		for _, ls := range stats.LocaleStats {
			byLocale[ls.Locale] = ls
		}

		// A view of some items derives those items alone. Blocks stored
		// without an item are seen only by a whole-stream derive.
		vw := viewWorkFrom(ctx)
		vw.leaveOut(len(waiting) > 0)
		if !wholeOrNil(vw) {
			if hasItems {
				return o.deriveItems(ctx, projectID, stream, vw, checks, stats, basis, needsPerson, locales, allLocales)
			}
			vw.makeWhole()
		}

		// Resolve each locale's totals, then check only the fully covered ones,
		// a check pass is pointless below full coverage, the locale is pending
		// regardless.
		type localeState struct {
			total      int
			translated int
		}
		states := make(map[string]localeState, len(locales))
		var toCheck []model.LocaleID
		for _, loc := range locales {
			l := string(loc)
			ls := byLocale[l]
			st := localeState{total: ls.TotalBlocks, translated: ls.TranslatedBlocks}
			if st.total == 0 {
				st.total = stats.TranslatableBlocks
			}
			if cov, ok := coverage[loc]; ok {
				st.total, st.translated = cov.total, cov.translated
			}
			// A target whose recorded basis names wording the block no longer
			// holds, or one a reviewer turned down, is not a translation this
			// project stands behind until the loop has drafted another.
			// Withheld from the produced count, it keeps the locale below full
			// coverage and the run pending on production, exactly as an
			// untranslated unit does.
			st.translated = max(st.translated-basis.forLocale(l).owed(), 0)
			states[l] = st
			if st.translated >= st.total {
				toCheck = append(toCheck, loc)
			}
		}
		var changedOnly []model.LocaleID
		for _, loc := range locales {
			if !slices.Contains(toCheck, loc) {
				changedOnly = append(changedOnly, loc)
			}
		}
		redrafts := o.newRedraftsOwed(ctx, projectID, stream)
		failing, err := countFailingBlocks(ctx, s.ContentStore, projectID, runStream(stream), toCheck, changedOnly, skipItems(needsPerson.skip, waiting), checks, redrafts, vw.decisions(ctx))
		if err != nil {
			return convergence.PassState{}, fmt.Errorf("load blocks for checks: %w", err)
		}
		vw.recordFailedFor(ctx)
		failingByLocale := failing.byLocale

		var pending []string
		produced := 0
		failingTotal := 0
		failingHere := map[string]int{}
		unitTotals := map[string]int{}
		for _, loc := range locales {
			l := string(loc)
			st := states[l]
			unitTotals[l] = st.total
			if st.translated < st.total {
				// Under-covered: pending on coverage alone, no need to check.
				produced += st.translated
				pending = append(pending, l)
				continue
			}
			// Fully covered: the bound checks demote failing units below the gate
			// (they read as not-produced for gating, like local up).
			failing := failingByLocale[loc]
			failingTotal += failing
			if failing > 0 {
				failingHere[l] = failing
			}
			effective := max(st.translated-failing, 0)
			produced += effective
			if effective < st.total {
				pending = append(pending, l)
			}
		}
		// A failing model draft not yet drafted again against its source is
		// owed that redraft, which the next pass makes.
		newlyOwed := redrafts.count()
		if vw != nil {
			newlyOwed += o.markRecheckFailures(ctx, vw, failing.byLocaleName())
			owed, unnamed := owedItems(pending, stats, basis, failing.byItem)
			// A language short of full coverage was not checked, so its
			// failing translations are not counted above. The items an
			// earlier recheck found failing there are still owed: their marks
			// stand for the checks this derive did not run.
			vw.addCheckFailedOwed(owed, pending, toCheck)
			vw.derivedAs(true, localeNames(locales), allLocales, owed, unnamed)
		}
		return convergence.PassState{
			Pending:         pending,
			Produced:        produced,
			FailingChecks:   failingTotal,
			FailingByLocale: failingHere,
			NewlyOwed:       newlyOwed,
			UnitTotals:      unitTotals,
		}, nil
	}
}

// localeNames spells locales as strings.
func localeNames(locales []model.LocaleID) []string {
	out := make([]string, 0, len(locales))
	for _, loc := range locales {
		out = append(out, string(loc))
	}
	return out
}

// owedItems names the items a whole-stream derive found owing work in each
// pending language: a target missing, owed a draft, or failing a check. A
// pending language whose shortfall no item accounts for (blocks stored
// without an item) is reported as unnamed.
func owedItems(pending []string, stats *platstore.TranslationDashboardStats, basis basisRollup, failingByItem map[model.LocaleID]map[string]int) (map[string]map[string]bool, bool) {
	owed := map[string]map[string]bool{}
	unnamed := false
	for _, l := range pending {
		named := false
		for _, it := range stats.ItemStats {
			for _, ls := range it.Locales {
				if ls.Locale != l {
					continue
				}
				translated := ls.TranslatedBlocks - basis.forItem(it.ItemName, l).owed()
				if translated < ls.TotalBlocks || failingByItem[model.LocaleID(l)][it.ItemName] > 0 {
					if owed[l] == nil {
						owed[l] = map[string]bool{}
					}
					owed[l][it.ItemName] = true
					named = true
				}
			}
		}
		if !named {
			unnamed = true
		}
	}
	return owed, unnamed
}

// deriveItems is the derive of a view that derives some items: each item's
// coverage in each language its rows name, then the checks over the items a
// language covers. A language none of the items names is not reported.
func (o *convergenceOrchestrator) deriveItems(
	ctx context.Context,
	projectID, stream string,
	vw *viewWork,
	checks *derivePointChecks,
	stats *platstore.TranslationDashboardStats,
	basis basisRollup,
	needsPerson needsPersonSet,
	locales []model.LocaleID,
	allLocales bool,
) (convergence.PassState, error) {
	type itemLocale struct{ total, translated int }
	byItem := map[string]map[string]platstore.LocaleTranslationStats{}
	for _, it := range stats.ItemStats {
		for _, ls := range it.Locales {
			if byItem[it.ItemName] == nil {
				byItem[it.ItemName] = map[string]platstore.LocaleTranslationStats{}
			}
			byItem[it.ItemName][ls.Locale] = ls
		}
	}

	owed := map[string]map[string]bool{}
	addOwed := func(item, l string) {
		if owed[l] == nil {
			owed[l] = map[string]bool{}
		}
		owed[l][item] = true
	}
	counts := map[string]map[string]itemLocale{} // locale → item → counts
	toCheck := map[string][]model.LocaleID{}     // item → covered locales to check
	for _, loc := range locales {
		l := string(loc)
		for _, item := range vw.items(l) {
			ls, ok := byItem[item][l]
			if !ok {
				continue // no translatable block in the language: nothing owed
			}
			c := itemLocale{total: ls.TotalBlocks, translated: max(ls.TranslatedBlocks-basis.forItem(item, l).owed(), 0)}
			if counts[l] == nil {
				counts[l] = map[string]itemLocale{}
			}
			counts[l][item] = c
			if c.translated < c.total {
				addOwed(item, l)
				continue
			}
			if !needsPerson.skip(item, loc) {
				toCheck[item] = append(toCheck[item], loc)
			}
		}
	}

	// The checks, one item's blocks at a time.
	failing := map[string]map[string]int{} // locale → item → failing blocks
	redrafts := o.newRedraftsOwed(ctx, projectID, stream)
	decisions := vw.decisions(ctx)
	items := make([]string, 0, len(toCheck))
	for item := range toCheck {
		items = append(items, item)
	}
	slices.Sort(items)
	for _, item := range items {
		err := platstore.EachBlockBatch(ctx, o.server.ContentStore,
			platstore.BlockQuery{ProjectID: projectID, Stream: runStream(stream), ItemName: item},
			platstore.DefaultBlockBatch,
			func(batch []*venue.StoredBlock) error {
				for _, sb := range batch {
					if sb == nil || sb.Block == nil || !sb.Block.Translatable {
						continue
					}
					for _, loc := range toCheck[item] {
						v := checks.verdict(ctx, item, sb.Block, loc)
						redraft := v.Failing != "" && redrafts.note(ctx, checks, sb, loc)
						decisions.note(sb, loc, v, redraft)
						if v.Failing != "" {
							l := string(loc)
							if failing[l] == nil {
								failing[l] = map[string]int{}
							}
							failing[l][item]++
						}
					}
				}
				return nil
			})
		if err != nil {
			return convergence.PassState{}, fmt.Errorf("load blocks for checks: %w", err)
		}
	}

	vw.recordFailedFor(ctx)

	var pending []string
	produced, failingTotal := 0, 0
	failingHere := map[string]int{}
	unitTotals := map[string]int{}
	for _, loc := range locales {
		l := string(loc)
		if len(counts[l]) == 0 {
			continue
		}
		for item, c := range counts[l] {
			unitTotals[l] += c.total
			f := failing[l][item]
			failingTotal += f
			produced += max(c.translated-f, 0)
			if f > 0 {
				failingHere[l] += f
				addOwed(item, l)
			}
		}
		if len(owed[l]) > 0 {
			pending = append(pending, l)
		}
	}
	newlyOwed := redrafts.count() + o.markRecheckFailures(ctx, vw, failing)
	vw.derivedAs(false, localeNames(locales), allLocales, owed, false)
	return convergence.PassState{
		Pending:         pending,
		Produced:        produced,
		FailingChecks:   failingTotal,
		FailingByLocale: failingHere,
		NewlyOwed:       newlyOwed,
		UnitTotals:      unitTotals,
	}, nil
}

// coverageCounts is one locale's block-derived coverage: how many blocks are
// translatable (the unit total) and how many of those carry a non-empty target.
type coverageCounts struct {
	total      int
	translated int
}

// blockCoverage derives coverage directly from the stored blocks for every
// locale asked about. It is the item-bookkeeping-free fallback the derive uses
// when the dashboard stats see zero units, the pending-work question ("does a
// translatable block lack a target for a configured locale?") must never depend
// on item rows existing.
//
// One walk answers for every locale, a batch at a time: the counts are the only
// thing that survives a batch. Asking per locale would read the corpus once per
// language, and reading it whole is what OOM-killed the server.
//
// The blocks of the items in leftOut are not counted.
func blockCoverage(
	ctx context.Context,
	cs platstore.ContentStore,
	projectID, stream string,
	locales []model.LocaleID,
	leftOut map[string]bool,
) (map[model.LocaleID]coverageCounts, error) {
	out := make(map[model.LocaleID]coverageCounts, len(locales))
	if len(locales) == 0 {
		return out, nil
	}
	for _, loc := range locales {
		out[loc] = coverageCounts{}
	}
	skip, err := sourceOnlyItems(ctx, cs, projectID, stream)
	if err != nil {
		return nil, err
	}
	err = platstore.EachBlockBatch(ctx, cs,
		platstore.BlockQuery{ProjectID: projectID, Stream: stream},
		platstore.DefaultBlockBatch,
		func(batch []*venue.StoredBlock) error {
			for _, sb := range batch {
				if sb == nil || sb.Block == nil || !sb.Block.AsksForTranslation() || skip[sb.ItemName] || leftOut[sb.ItemName] {
					continue
				}
				for _, loc := range locales {
					c := out[loc]
					c.total++
					if convergence.TargetState(sb.Block, string(loc)) != "" {
						c.translated++
					}
					out[loc] = c
				}
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// countFailingBlocks runs the project's checks over each locale's translated
// blocks and returns how many carry an error-severity finding, the units the
// gate must demote. At full coverage every translatable block has a target for
// the locale, so the check tool always reads a real translation.
//
// Batched, and every locale answered in the one walk: the counts per locale and
// per item are all that outlives a batch.
//
// The locales of changedOnly are below full coverage, so the checks do not run
// there. A model's draft there that changed text its source keeps as written
// (jobs.ChangedProtectedText) still counts against its item, by item only, so
// the item is owed a job that drafts it again; the locale's count is left to
// the checks.
func countFailingBlocks(
	ctx context.Context,
	cs platstore.ContentStore,
	projectID, stream string,
	locales, changedOnly []model.LocaleID,
	excluded func(item string, loc model.LocaleID) bool,
	checks *derivePointChecks,
	redrafts *redraftsOwed,
	decisions *viewDecisions,
) (failingCounts, error) {
	out := failingCounts{
		byLocale: make(map[model.LocaleID]int, len(locales)),
		byItem:   map[model.LocaleID]map[string]int{},
	}
	if len(locales) == 0 && len(changedOnly) == 0 {
		return out, nil
	}
	countItem := func(loc model.LocaleID, item string) {
		if out.byItem[loc] == nil {
			out.byItem[loc] = map[string]int{}
		}
		out.byItem[loc][item]++
	}
	for _, loc := range locales {
		out.byLocale[loc] = 0
	}
	skip, err := sourceOnlyItems(ctx, cs, projectID, stream)
	if err != nil {
		return failingCounts{}, err
	}
	err = platstore.EachBlockBatch(ctx, cs,
		platstore.BlockQuery{ProjectID: projectID, Stream: stream},
		platstore.DefaultBlockBatch,
		func(batch []*venue.StoredBlock) error {
			for _, sb := range batch {
				if sb == nil || sb.Block == nil || !sb.Block.Translatable || skip[sb.ItemName] {
					continue
				}
				for _, loc := range locales {
					if excluded != nil && excluded(sb.ItemName, loc) {
						continue
					}
					v := checks.verdict(ctx, sb.ItemName, sb.Block, loc)
					redraft := v.Failing != "" && redrafts.note(ctx, checks, sb, loc)
					decisions.note(sb, loc, v, redraft)
					if v.Failing != "" {
						out.byLocale[loc]++
						countItem(loc, sb.ItemName)
					}
				}
				for _, loc := range changedOnly {
					if excluded != nil && excluded(sb.ItemName, loc) {
						continue
					}
					if jobs.ChangedProtectedText(sb.Block, loc) {
						countItem(loc, sb.ItemName)
					}
				}
			}
			return nil
		})
	if err != nil {
		return failingCounts{}, err
	}
	return out, nil
}

// failingCounts is how many blocks fail the checks, per locale and per item.
type failingCounts struct {
	byLocale map[model.LocaleID]int
	byItem   map[model.LocaleID]map[string]int
}

// byLocaleName is byItem keyed by the locale's name.
func (f failingCounts) byLocaleName() map[string]map[string]int {
	out := make(map[string]map[string]int, len(f.byItem))
	for loc, items := range f.byItem {
		out[string(loc)] = items
	}
	return out
}

// produceFunc builds the server venue's Produce: enqueue the missing-block
// translation jobs for one locale, wait for the job queue to drain them, and
// stream progress. Progress (Done) is counted in blocks, the locale's
// translated-block count. That matches the block-count Units denominator the
// loop's locale_start carries. Job counts (one job per item) would render
// 3/500 for a 3-item, 500-block locale.
//
// runID scopes the pass's AI token usage to the run, so the terminal event
// reports what the run spent. It is empty in tests that drive a bare produce,
// which report no usage.
func (o *convergenceOrchestrator) produceFunc(projectID, stream, runID string) func(context.Context, string, int, *convergence.Emitter) (convergence.PassProduction, error) {
	s := o.server
	return func(ctx context.Context, locale string, pass int, emit *convergence.Emitter) (convergence.PassProduction, error) {
		// The last poll's token sum is the pass's total (a job's tokens_used grows
		// with each chunk), added on every exit path so a canceled pass still
		// reports what it used before the cancel.
		passTokens := 0
		defer func() { o.addRunTokens(runID, passTokens) }()

		if s.JobStore == nil || s.JobQueue == nil || s.ContentStore == nil {
			return convergence.PassProduction{}, nil // no job infra: nothing produced, the loop parks
		}
		proj, err := s.ContentStore.GetProject(ctx, projectID)
		if err != nil {
			return convergence.PassProduction{}, fmt.Errorf("load project: %w", err)
		}
		// What the locale has already, for a pass that drafts nothing there: a
		// run held before its first draft says how far the locale is.
		count := func(ctx context.Context) (int, error) {
			return o.localeTranslatedBlocks(ctx, proj, stream, locale)
		}
		translated, _ := count(ctx) // a count that fails reports nothing
		stands := passSplit(translated, 0, 0)
		if stands.Done > 0 {
			emit.Emit(convergence.Event{
				Type: convergence.EventUnitProgress, Pass: pass, Locale: locale,
				Done: stands.Done, ViaDraft: stands.ViaDraft,
			})
		}
		items, err := s.ContentStore.ListItems(ctx, projectID, runStream(stream))
		if err != nil {
			return convergence.PassProduction{}, fmt.Errorf("list items: %w", err)
		}
		// A source-only item owes no translation, so it gets no job and is
		// held for no reason.
		sourceOnly, err := sourceOnlyItems(ctx, s.ContentStore, projectID, runStream(stream))
		if err != nil {
			return convergence.PassProduction{}, err
		}
		waiting, err := o.firstImportItems(ctx, projectID, stream)
		if err != nil {
			return convergence.PassProduction{}, err
		}
		var itemNames []string
		for _, it := range items {
			if !sourceOnly[it.Name] && !waiting[it.Name] {
				itemNames = append(itemNames, it.Name)
			}
		}
		// An item that needs a person in this language gets no job.
		itemNames = o.withoutNeedsPerson(ctx, projectID, stream, locale, itemNames)
		// A view drafts the items its last derive found owing work, of the
		// items it covers: an item whose recheck passed gets no job. A whole
		// view whose derive found owed work no item names drafts every item.
		if vw := viewWorkFrom(ctx); !wholeOrNil(vw) {
			itemNames = slices.DeleteFunc(itemNames, func(name string) bool {
				return !vw.covers(name, locale) || !vw.owes(name, locale)
			})
		} else if vw != nil && vw.namesOwed() {
			itemNames = slices.DeleteFunc(itemNames, func(name string) bool {
				return !vw.owes(name, locale)
			})
		}
		if len(itemNames) == 0 {
			return stands, nil
		}

		// Source-first convergence: before spawning translation jobs, drop
		// any item whose source blocks are all below the translate_after
		// level. Those are held in the needs-work set with source_not_ready
		// rather than translating an unsettled source, until a completed
		// source review releases them or a mark of the item (a push of its
		// source) returns them to needs_work. A partially-ready item stays
		// (the worker translates only its ready blocks). When the whole
		// locale has nothing producible and some source is held, the run
		// parks on source review instead of spinning.
		producible, blocked, gErr := o.gateItemsBySource(ctx, projectID, stream, itemNames)
		if gErr != nil {
			return convergence.PassProduction{}, gErr
		}
		if len(blocked) > 0 {
			o.holdWork(ctx, projectID, stream, locale, blocked, convergence.StallSourceNotReady)
		}
		if len(producible) == 0 {
			if len(blocked) > 0 {
				return convergence.PassProduction{}, errStallSourceNotReady
			}
			return stands, nil // nothing to do (already covered), not a hold
		}
		itemNames = producible

		// A read-only workspace gets no translation, recycled or drafted.
		if s.readOnly(ctx, proj.WorkspaceID) != nil {
			o.holdWork(ctx, projectID, stream, locale, itemNames, StallReadOnly)
			return stands, errStallReadOnly
		}

		// An overlay recycles once per view and drafts
		// nothing: what recycling left owing is held (convergence_overlay.go).
		overlay, err := o.overlayPass(ctx, projectID, stream, runID, locale, itemNames)
		if err != nil {
			return convergence.PassProduction{}, err
		}

		// A branch's drafts queue behind main's. An overlay's recycling
		// calls no provider, so it waits for nothing.
		if !overlay {
			if err := o.awaitMainDrafts(ctx, projectID, stream, emit); err != nil {
				return convergence.PassProduction{}, err
			}
		}

		pushID := passJobs(runID, pass, locale)
		// A gate that refuses (credits, the monthly AI quota, the platform's
		// AI outage) returns a hold. Content memory first answers what it can,
		// with no AI spend (recycleBeforeHold); the items it did not finish
		// are held in the needs-work set with the gate's reason, and driveWith
		// parks the run with the reason as its stall_reason (theme C). When
		// memory finished every item there is nothing to hold, and the loop
		// derives again. Work so far is untouched.
		jobIDs, err := s.createTranslationJobs(ctx, proj, runStream(stream), itemNames, []string{locale}, pushID, o.workspaceSlug(ctx, proj), "")
		var hold *stallError
		if errors.As(err, &hold) && hold.hold {
			var recycled convergence.PassProduction
			if recyclesBeforeHold(hold.reason) {
				var rerr error
				recycled, itemNames, rerr = o.recycleBeforeHold(ctx, proj, stream, locale, itemNames, pushID, pass, emit)
				if rerr != nil {
					return recycled, rerr
				}
				if len(itemNames) == 0 {
					return recycled, nil
				}
			}
			o.holdWork(ctx, projectID, stream, locale, itemNames, hold.reason)
			return recycled, err
		}
		if err != nil {
			return convergence.PassProduction{}, err
		}
		if len(jobIDs) == 0 {
			return stands, nil
		}
		// Recycling is no draft: an overlay's jobs name no provider, count no
		// attempt and ask for no review.
		if !overlay && o.firstDraft(runID) {
			emit.Emit(convergence.Event{
				Type:    convergence.EventLog,
				Stage:   convergence.StageAITranslate,
				Pass:    pass,
				Message: s.draftedByMessage(ctx, proj),
			})
		}
		if vw := viewWorkFrom(ctx); vw != nil && !overlay {
			vw.recordDrafted(locale, itemNames)
		}
		// The gate let the drafts through: work a gate held earlier is
		// needs_work again, and the run clears it when it ends.
		o.releaseHeldItems(ctx, projectID, stream, locale, itemNames)
		// Job completion is the "this pass is done producing" signal; the
		// translated-BLOCK count is the reported progress, counted again when a
		// job moved on (localeProgress). Each translation job records how many
		// blocks it recycled from the project's content memory and how many it
		// sent to the AI translator. The splits are summed across the locale's
		// jobs, and every other translated block is one the store already held
		// (passSplit).
		progress := &localeProgress{count: count, emit: emit, pass: pass, locale: locale}
		var split convergence.PassProduction
		// A run that stops while its jobs wait (canceled, failed in a
		// sibling locale, or left for another server) takes back the jobs
		// that never started rather than leave them for the worker. The run
		// that comes next derives its own work from the state then. A job
		// that escapes this, because the server crashed first, runs and
		// drafts what its item still owes.
		defer func() {
			if ctx.Err() != nil {
				o.holdUnstartedJobs(ctx, pushID)
			}
		}()
		for {
			if err := ctx.Err(); err != nil {
				return split, err
			}
			jobList, err := s.JobStore.ListJobsByPushID(ctx, pushID)
			if err != nil {
				return split, fmt.Errorf("poll jobs: %w", err)
			}
			inProgress := 0
			tokens := 0
			for _, j := range jobList {
				tokens += j.TokensUsed
				if j.Status != jobs.StatusCompleted && j.Status != jobs.StatusFailed {
					inProgress++
				}
			}
			o.sayLeftOut(ctx, projectID, stream, runID, pass, jobList, emit)
			passTokens = tokens
			split = progress.update(ctx, jobList)
			// A job the platform's AI service refused means the rest of the
			// run would meet the same refusal, and so would every later pass.
			// Hold the work now. The push's queued jobs stay: each recycles
			// what content memory holds and stops before its AI step, so the
			// service is not asked again (jobs.refusedInBatch).
			if stop := aiOutageStop(jobList); stop != nil {
				o.holdWork(ctx, projectID, stream, locale, stillOwing(jobList, itemNames), stop.reason)
				return split, stop
			}
			if inProgress == 0 {
				return split, nil
			}
			select {
			case <-ctx.Done():
				return split, ctx.Err()
			case <-time.After(convergePollInterval):
			}
		}
	}
}

// passSplit says where the translated blocks of a locale came from, as
// convergence.PassProduction counts them: ViaMemory the blocks the pass's jobs
// recycled from content memory, ViaAI the blocks they sent to the translator,
// and ViaDraft every other translated block, a target the store already held.
// The jobs' counts are capped at the translated total, which a lagging
// dashboard stat can trail, so ViaMemory + ViaAI + ViaDraft always equals Done.
func passSplit(translated, viaMemory, viaAI int) convergence.PassProduction {
	if translated <= 0 {
		return convergence.PassProduction{}
	}
	viaMemory = min(max(viaMemory, 0), translated)
	viaAI = min(max(viaAI, 0), translated-viaMemory)
	return convergence.PassProduction{
		Done:      translated,
		ViaMemory: viaMemory,
		ViaAI:     viaAI,
		ViaDraft:  translated - viaMemory - viaAI,
	}
}

// localeTranslatedBlocks returns the current translated-block count for a
// locale: of the whole stream, or of the items a view derives. A run asks
// whenever one of its jobs moves on, so the store counts and no block is read.
// A source-only collection owes no translation, and the locale's total leaves
// its items out too, like the files of a first import that wait for a person.
func (o *convergenceOrchestrator) localeTranslatedBlocks(ctx context.Context, proj *platstore.Project, stream, locale string) (int, error) {
	cs := o.server.ContentStore
	translated, err := cs.CountItemTranslations(ctx, proj.ID, runStream(stream), locale)
	if err != nil {
		return 0, err
	}
	skip, err := sourceOnlyItems(ctx, cs, proj.ID, runStream(stream))
	if err != nil {
		return 0, err
	}
	waiting, err := o.firstImportItems(ctx, proj.ID, stream)
	if err != nil {
		return 0, err
	}
	vw := viewWorkFrom(ctx)
	total := 0
	for item, n := range translated {
		if !skip[item] && !waiting[item] && vw.covers(item, locale) {
			total += n
		}
	}
	return total, nil
}

// workspaceSlug best-effort resolves a project's workspace slug for job quota
// attribution ("_anon" when unknown, matching the auto-translate path).
func (o *convergenceOrchestrator) workspaceSlug(ctx context.Context, proj *platstore.Project) string {
	if proj.WorkspaceID != "" && o.server.AuthStore != nil {
		if ws, err := o.server.AuthStore.GetWorkspace(ctx, proj.WorkspaceID); err == nil && ws.Slug != "" {
			return ws.Slug
		}
	}
	return "_anon"
}

// createCompletionReviewTasks creates the per-locale review tasks for the
// drafts a stream queued in a quiet period (work.drafted), reusing the
// retired create-review-tasks automation's logic (on by default; a project
// opting out via workflow_enabled=false creates none; deduped per locale).
// items names the drafted items, so each task points back at the work that
// produced it (F11); empty names every item of the stream.
func (o *convergenceOrchestrator) createCompletionReviewTasks(ctx context.Context, projectID, stream, items string) {
	if items == "" {
		items = o.streamItemNames(ctx, projectID, stream)
	}
	ev := platev.Event{
		Type:      platev.EventPushAutomationsCompleted,
		Source:    "convergence",
		ProjectID: projectID,
		Data:      map[string]string{"stream": runStream(stream), "items": items},
	}
	o.server.createReviewTasks(ctx, event.AutomationAction{Config: map[string]string{"mode": "review"}}, ev, "")
}

// createSourceReviewTasks is the hold-on-source action (epic 019): when a
// stream held work because its source is below the translate_after level
// (work.held with source_not_ready), it fans out the "Review source content
// before translation" task by reusing the existing create_source_review
// automation (Bowrain AD-014). The synthetic event carries the stream's items
// and the blocked-on-source count, so the task, and the source review queue
// it lands in, points back at the work that held. A settled source (or a
// lowered translate_after level) releases the held work.
func (o *convergenceOrchestrator) createSourceReviewTasks(ctx context.Context, projectID, stream, blockedOnSource string) {
	ev := platev.Event{
		Type:      platev.EventPushCompleted,
		Source:    "convergence",
		ProjectID: projectID,
		Data: map[string]string{
			"stream":            runStream(stream),
			"items":             o.streamItemNames(ctx, projectID, stream),
			"blocked_on_source": blockedOnSource,
			"stall_reason":      convergence.StallSourceNotReady,
		},
	}
	o.server.createSourceReviewTask(ctx, ev, "")
}

// streamItemNames lists the stream's items, comma-separated; "" when the
// content store is absent or the list fails.
func (o *convergenceOrchestrator) streamItemNames(ctx context.Context, projectID, stream string) string {
	if o.server.ContentStore == nil {
		return ""
	}
	list, err := o.server.ContentStore.ListItems(ctx, projectID, runStream(stream))
	if err != nil {
		return ""
	}
	names := make([]string, 0, len(list))
	for _, it := range list {
		names = append(names, it.Name)
	}
	return strings.Join(names, ",")
}

// stallError is a Produce failure that is really a labeled stall (out of
// credits, no AI key, rate-limited) rather than a hard error. The loop
// surfaces it as an error because production could not advance; driveWith
// unwraps it to a PARKED run carrying the machine-readable reason and a human
// message, keeping the work so far (strategy 2026-07-dogfood doc 06, theme C).
type stallError struct {
	reason  convergence.StallReason
	message string
	// failed ends the run as failed rather than parked: nothing the run
	// could do would advance it, and another pass would only repeat the
	// refused calls.
	failed bool
	// hold says a gate refused the work: the items the production would
	// have drafted are held with reason in the needs-work set, and their
	// release starts the stream's next run (convergence_holds.go). cause is
	// the raw failure, for the operator, never shown to the workspace.
	hold  bool
	cause string
}

func (e *stallError) Error() string { return e.message }

// StallNeedsCredits is the platform-only stall reason: the credit pre-check
// refused to produce (a zero-credit workspace). Work so far is saved, and the
// refused work is held until the workspace has credits again. Credits are a platform concept, so this reason lives with
// the server rather than in the framework's open StallReason vocabulary. The
// wire value is fixed, it is carried on run events and persisted on run rows.
const StallNeedsCredits convergence.StallReason = "needs_credits"

// errStallNeedsCredits is the typed refusal a zero-credit platform-key
// production returns instead of a silent empty job list. Its message is the
// same two-ways-forward copy the enqueue handler surfaces.
var errStallNeedsCredits = &stallError{
	reason:  StallNeedsCredits,
	message: "out of platform credits. Buy a credit pack, wait for the 1st of the month, or configure your own AI provider key",
	hold:    true,
}

// StallQuotaExceeded is the platform-only stall reason for a workspace that has
// reached its monthly AI usage limit, the cap the worker enforces on every AI
// job (jobs.QuotaStore). Work so far is saved, and the refused work is held
// until the limit resets or is raised. The wire value is fixed: it is carried on run
// events and persisted on run rows.
const StallQuotaExceeded convergence.StallReason = "quota_exceeded"

// errStallQuotaExceeded is the refusal a production returns when the workspace
// is over its usage limit, so the run parks once instead of spawning jobs that
// would each fail on arrival.
var errStallQuotaExceeded = &stallError{
	reason:  StallQuotaExceeded,
	message: "this workspace has reached its monthly AI usage limit. Work so far is saved; it continues when the limit resets or is raised",
	hold:    true,
}

// StallReadOnly is the platform-only stall reason for a workspace that became
// read-only while it had content to translate: its trial or its subscription ended.
// Work so far is saved, and the rest is held until the workspace has a plan again.
// The wire value is fixed: it is carried on run events and persisted on run rows.
const StallReadOnly convergence.StallReason = "read_only"

// errStallReadOnly is what a production returns in a read-only workspace, so the run
// parks once and nothing is written or queued.
var errStallReadOnly = &stallError{
	reason:  StallReadOnly,
	message: "this workspace is read-only. Work so far is saved; it continues when the owner subscribes under Settings, Billing",
	hold:    true,
}

// errStallNoTargetLocales is the typed hold a derive returns when the project
// has no configured target languages: there is no locale to converge toward, so
// the run PARKS on configuration ("no target languages configured") instead of
// false-reading "Up to date" over untranslated source. Same message the local
// venue (`kapi up`) refuses with.
var errStallNoTargetLocales = &stallError{
	reason:  convergence.StallNoTargetLocales,
	message: "no target languages configured. Add target languages to the project, then run again",
}

// errStallSourceNotReady is the typed hold a locale returns when every block it
// would translate is below the translate_after level: rather than fan an unsettled,
// non-compliant, un-term-checked source out to N locales (only to redo it when the
// source changes), the run HOLDS on source and routes to source review. This is
// a first-class outcome, no AI is spent, no work is discarded, distinct from
// an out-of-credits stall (strategy 2026-07-dogfood doc 07 / roadmap epic 019).
var errStallSourceNotReady = &stallError{
	reason:  convergence.StallSourceNotReady,
	message: "source not ready. Settle your source first (terminology, brand, source checks), or set defaults.translate_after: none to translate anyway",
}

// parkedStallReason labels an ordinary parked outcome (no typed stall error):
// checks_failing when the bound checks demoted units below the gate, otherwise
// no_progress (genuine pending work the flow cannot advance unaided). This is
// the "real pending review" case, distinct from an out-of-credits block.
//
// It deliberately does NOT return source_not_ready: a partial run, one that
// translated the ready items and left only the source-held remainder pending,
// still produced real translations that must enter the translation review
// queue. Labeling it source_not_ready would route it to source review and skip
// the completion tasks (driveWith), stranding the translated work. A PURE hold
// (no ready items) never reaches here: produceFunc returns the typed
// errStallSourceNotReady, which driveWith matches before this path. The
// blocked-on-source count still rides on the run row for the UI either way.
func parkedStallReason(final convergence.PassState) convergence.StallReason {
	if final.FailingChecks > 0 {
		return convergence.StallChecksFailing
	}
	return convergence.StallNoProgress
}

// trackRunStarted emits the convergence_run_started analytics event (epic 018
// spine, theme D). Distinct-id is the workspace (falling back to the project),
// matching the service layer's system-event convention.
func (o *convergenceOrchestrator) trackRunStarted(ctx context.Context, run *bstore.ConvergenceRun) {
	if o.server.PostHogClient == nil {
		return
	}
	wsID := o.projectWorkspaceID(ctx, run.ProjectID)
	props := analytics.Props(wsID, run.ProjectID)
	props["trigger"] = run.Trigger
	// Cold-start cohort: is this the workspace's first convergence run ever?
	// It is the cohort the one-time new-workspace grant has to cover, so every
	// run event carries it (grant sizing).
	props[analytics.PropFirstRun] = o.server.isFirstConvergenceRun(ctx, wsID, run.ProjectID, run.CreatedAt, run.ID)
	o.server.trackEvent(convergenceDistinctID(wsID, run.ProjectID), analytics.EventConvergenceRunStarted, props)
}

// isFirstConvergenceRun reports whether no convergence run precedes the given
// one anywhere in the workspace, the cold-start cohort marker (`first_run`).
// Scope is the WORKSPACE, not the project: the question the one-time grant has
// to answer is "does a brand-new workspace's first project fit inside it", and
// a second project's first run is no longer cold-start. It degrades to project
// scope when the workspace is unknown (anonymous/self-hosted projects), and to
// false when the run store is unavailable, analytics never fail an operation.
//
// runID is excluded from the probe (the row usually already exists), so the
// answer is identical whether it is asked at start or at the terminal state.
func (s *Server) isFirstConvergenceRun(ctx context.Context, workspaceID, projectID string, at time.Time, runID string) bool {
	if s.ConvergenceRunStore == nil {
		return false
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	scope := []string{projectID}
	if workspaceID != "" {
		if ids := s.workspaceProjectIDs(ctx, workspaceID); len(ids) > 0 {
			scope = ids
		}
	}
	had, err := s.ConvergenceRunStore.HasRunBefore(ctx, scope, at, runID)
	if err != nil {
		slog.Debug("convergence: first-run probe failed", "project", projectID, "error", err)
		return false
	}
	return !had
}

// workspaceProjectIDs lists the workspace's project ids (nil when unknown),
// the scope of the workspace-wide first-run probe.
func (s *Server) workspaceProjectIDs(ctx context.Context, workspaceID string) []string {
	if s.ContentStore == nil || workspaceID == "" {
		return nil
	}
	projects, err := s.ContentStore.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil {
		return nil
	}
	var ids []string
	for _, p := range projects {
		if p != nil {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

// projectWorkspaceID best-effort resolves a project's workspace for analytics
// scope ("" when unknown, which the Props helper omits).
func (o *convergenceOrchestrator) projectWorkspaceID(ctx context.Context, projectID string) string {
	if o.server.ContentStore == nil {
		return ""
	}
	if proj, err := o.server.ContentStore.GetProject(ctx, projectID); err == nil && proj != nil {
		return proj.WorkspaceID
	}
	return ""
}

// workspaceSlugFor resolves a workspace id to the slug the activity feed and
// the notification preferences are keyed on. Empty when unresolvable, which
// only costs the entry its workspace filter, never the entry itself, because
// the recorder falls back to the workspace id.
func (o *convergenceOrchestrator) workspaceSlugFor(ctx context.Context, workspaceID string) string {
	if workspaceID == "" || o.server.AuthStore == nil {
		return ""
	}
	ws, err := o.server.AuthStore.GetWorkspace(ctx, workspaceID)
	if err != nil || ws == nil {
		return ""
	}
	return ws.Slug
}

// standingJSON renders a run's per-language standing for an event's data, or
// "" when the run has none.
func standingJSON(standing []bstore.ConvergenceLocaleStanding) string {
	if len(standing) == 0 {
		return ""
	}
	raw, err := json.Marshal(standing)
	if err != nil {
		return ""
	}
	return string(raw)
}

// convergenceDistinctID picks the PostHog distinct-id for a run's system events
// (no user in scope): the workspace, falling back to the project, the same
// convention service-layer system events use.
func convergenceDistinctID(workspaceID, projectID string) string {
	if workspaceID != "" {
		return workspaceID
	}
	return projectID
}
