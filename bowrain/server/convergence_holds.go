package server

import (
	"context"
	"log/slog"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
)

// Held work (#4398). When a gate refuses to queue a draft, because the
// platform's AI service is out (StallAIUnavailable), the workspace is out of
// credits (StallNeedsCredits) or over its monthly AI quota
// (StallQuotaExceeded), the run holds the items and language it would have
// drafted with that reason, queues nothing, and parks. An item whose source is
// all below the translate_after level is held with source_not_ready. A held
// row starts no run, and a view of some items that ends while its stream
// holds work parks with the hold's reason. The files of a first import are held
// with first_import when they arrive (convergence_first_import.go).

// Releases. A release moves a stream's held rows back to needs_work and starts the
// stream's run:
//
//   - The outage monitor releases ai_unavailable work when the outage ends,
//     one stream per slot across the platform, main streams first and then
//     the newest marks (releaseOutageHolds).
//   - A change to a workspace's credits or plan releases its needs_credits,
//     quota_exceeded and read_only work at once (releaseBudgetHolds), and every server
//     rechecks the held workspaces on a slow tick, which also catches a
//     monthly reset or a raised quota.
//   - An accepted source approval and another translate_after level release
//     the project's source_not_ready work (releaseSourceHolds).
//   - A change to a workspace's AI provider configuration releases its
//     provider_quota and needs_ai_key work (releaseProviderHolds).
//   - A person who starts a run releases the first_import work of the stream
//     (startByPerson, releaseFirstImport).

// Marks. A mark on a held row (a push, a new language, a source text edited or
// approved here, a changed term or voice) returns it to needs_work too: the run it
// starts asks the gate again. A changed term marks every item with a source that
// fails, because the term that held it may be gone and names no text any more.
// Of these, a first_import row takes only a mark for a changed source of its own
// file (store.MarkWork).

// triggerHoldReleased is the trigger of a run started by a release.
const triggerHoldReleased = "hold_released"

// budgetHoldReasons are the hold reasons that a workspace's credits, quota and plan
// release.
var budgetHoldReasons = []string{StallNeedsCredits, StallQuotaExceeded, StallReadOnly}

// holdWork holds the items in the locale with the gate's reason. A failure is
// logged: the run parks with the reason either way, and the next mark or run
// asks the gate again.
func (o *convergenceOrchestrator) holdWork(ctx context.Context, projectID, stream, locale string, items []string, reason convergence.StallReason) {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return
	}
	if vw := viewWorkFrom(ctx); vw != nil {
		vw.recordHeld(reason, len(items))
	}
	ctx = context.WithoutCancel(ctx)
	if err := runs.HoldWork(ctx, projectID, runStream(stream), locale, items, reason); err != nil {
		slog.WarnContext(ctx, "convergence: holding refused work failed",
			"project", projectID, "stream", stream, "locale", locale, "reason", reason, "error", err)
	}
}

// streamHoldReason returns the reason the stream holds work for, or "" when
// it holds none or the read fails, which is logged.
func (o *convergenceOrchestrator) streamHoldReason(ctx context.Context, projectID, stream string) string {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return ""
	}
	reason, err := runs.StreamHoldReason(ctx, projectID, runStream(stream))
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the stream's held work failed",
			"project", projectID, "stream", stream, "error", err)
		return ""
	}
	return reason
}

// holdMessage is the plain sentence a run parked on a stream's held work
// carries for the hold's reason, the one the run that held the work carried.
// A reason with no sentence of its own gives none.
func holdMessage(reason string) string {
	for _, stop := range []*stallError{errStallNeedsCredits, errStallQuotaExceeded, errStallReadOnly, errStallDraftingOff, errStallProviderQuota, errStallNeedsAIKey, errStallFirstImport, outageHold("")} {
		if stop.reason == reason {
			return stop.message
		}
	}
	return ""
}

// releaseHeldItems returns the items in the locale to needs_work once their
// drafts are queued after all.
func (o *convergenceOrchestrator) releaseHeldItems(ctx context.Context, projectID, stream, locale string, items []string) {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return
	}
	if err := runs.ReleaseHeldItems(ctx, projectID, runStream(stream), locale, items); err != nil {
		slog.WarnContext(ctx, "convergence: releasing held items whose drafts were queued failed",
			"project", projectID, "stream", stream, "locale", locale, "error", err)
	}
}

// releaseOutageHolds releases one stream's ai_unavailable work when this
// server holds the platform's next release slot, which ClaimRelease hands out
// only while no outage is open or suspected.
func (o *convergenceOrchestrator) releaseOutageHolds(ctx context.Context) {
	runs := o.server.ConvergenceRunStore
	held, err := runs.HeldStreams(ctx, []string{StallAIUnavailable}, 0)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: listing held work failed", "error", err)
		return
	}
	if len(held) == 0 {
		return
	}
	ok, err := o.server.AIOutage.ClaimRelease(ctx, o.outage.releaseEvery)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: claiming a release slot failed", "error", err)
		return
	}
	if !ok {
		return
	}
	for _, h := range held {
		if o.releaseStream(ctx, h.ProjectID, h.Stream, h.Reason) {
			return
		}
	}
}

// releaseBudgetHolds releases the work held on credits or quota whose gate is
// open again. A workspaceID rechecks that workspace's streams, all of them,
// selected by workspace in the query. An empty workspaceID rechecks every
// workspace with such work, a page at a time, until every held stream has
// been visited.
func (o *convergenceOrchestrator) releaseBudgetHolds(ctx context.Context, workspaceID string) {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return
	}
	type gate struct{ projectID, reason string }
	open := map[gate]bool{} // the gate is open for the project's work held for the reason
	release := func(held []bstore.HeldStream) {
		for _, h := range held {
			key := gate{h.ProjectID, h.Reason}
			gateOpen, seen := open[key]
			if !seen {
				gateOpen = o.budgetGateOpen(ctx, h.ProjectID, workspaceID, h.Reason)
				open[key] = gateOpen
			}
			if gateOpen {
				o.releaseStream(ctx, h.ProjectID, h.Stream, h.Reason)
			}
		}
	}
	if workspaceID != "" {
		held, err := runs.WorkspaceHeldStreams(ctx, workspaceID, budgetHoldReasons)
		if err != nil {
			slog.WarnContext(ctx, "convergence: listing work held on credits or quota failed", "error", err)
			return
		}
		release(held)
		return
	}
	var after bstore.HeldStream
	for {
		held, err := runs.HeldStreamsAfter(ctx, budgetHoldReasons, after, heldStreamsPage)
		if err != nil {
			slog.WarnContext(ctx, "convergence: listing work held on credits or quota failed", "error", err)
			return
		}
		release(held)
		if len(held) < heldStreamsPage {
			return
		}
		after = held[len(held)-1]
	}
}

// heldStreamsPage is how many held streams the all-workspace budget recheck
// reads at a time.
const heldStreamsPage = 200

// budgetGateOpen reports whether the gate that held the project's work for
// reason would now queue a draft. With a workspaceID it answers only for that
// workspace's projects, and false for any other.
func (o *convergenceOrchestrator) budgetGateOpen(ctx context.Context, projectID, workspaceID string, reason convergence.StallReason) bool {
	s := o.server
	if s.ContentStore == nil {
		return false
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading a project with held work failed", "project", projectID, "error", err)
		return false
	}
	if workspaceID != "" && proj.WorkspaceID != workspaceID {
		return false
	}
	if s.readOnly(ctx, proj.WorkspaceID) != nil {
		return false
	}
	switch reason {
	case StallReadOnly:
		return true
	case StallNeedsCredits:
		// Work stays held while the workspace's provider cannot be read.
		providerConfigID, _ := s.translationJobProvider(ctx, proj)
		return providerConfigID != jobs.WorkspaceProviderConfig &&
			!s.insufficientPlatformCredits(ctx, proj.WorkspaceID, providerConfigID)
	case StallQuotaExceeded:
		return !s.projectAIMetered(ctx, proj) || !s.overAIQuota(ctx, proj.WorkspaceID)
	}
	return false
}

// overAIQuota reports whether the workspace has used its monthly AI quota. A
// check that fails reports false, as the pre-check in createTranslationJobs
// does: the worker checks again.
func (s *Server) overAIQuota(ctx context.Context, workspaceID string) bool {
	if s.QuotaStore == nil {
		return false
	}
	remaining, err := s.QuotaStore.CheckQuota(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "reading the workspace's AI quota failed; treating it as available",
			"workspace", workspaceID, "error", err)
		return false
	}
	return remaining <= 0
}

// releaseStream releases the rows and opens or joins a run in one commit.
// Of several servers releasing the same hold, only the winner nudges the
// reconciler. If the transaction fails, the work stays held.
func (o *convergenceOrchestrator) releaseStream(ctx context.Context, projectID, stream, reason string) bool {
	run := &bstore.ConvergenceRun{ProjectID: projectID, Stream: stream, Trigger: triggerHoldReleased}
	n, started, err := o.server.ConvergenceRunStore.ReleaseHeldAndOpenRun(ctx, run, reason)
	if err != nil {
		slog.WarnContext(ctx, "convergence: releasing held work failed",
			"project", projectID, "stream", stream, "reason", reason, "error", err)
		return false
	}
	if n == 0 {
		return false
	}
	log := slog.Default()
	if started {
		ctx = context.WithoutCancel(ctx)
		o.trackRunStarted(ctx, run)
		o.publishStreamChanged(ctx, run)
		log = log.With("run", run.ID)
	}
	o.nudge()
	log.InfoContext(ctx, "convergence: released held work",
		"project", projectID, "stream", stream, "reason", reason, "rows", n, "started", started)
	return true
}

// releaseSourceHolds releases the project's work held on source after a source
// approval is accepted or the project's translate_after level changes, and
// starts the run of each stream it released. The run settles the source again,
// so work whose source is still below the translate_after level is held again.
func (s *Server) releaseSourceHolds(ev platev.Event) error {
	if s.convergence == nil || s.ContentStore == nil || s.ConvergenceRunStore == nil || ev.ProjectID == "" {
		return nil
	}
	// Event-bus callback: the release outlives the request that completed
	// the review.
	ctx := context.Background()
	streams, err := s.ContentStore.ListStreams(ctx, ev.ProjectID, false)
	if err != nil {
		slog.WarnContext(ctx, "convergence: listing a project's streams to release source holds failed",
			"project", ev.ProjectID, "error", err)
		return nil
	}
	for _, st := range streams {
		s.convergence.releaseStream(ctx, ev.ProjectID, runStream(st.Name), convergence.StallSourceNotReady)
	}
	return nil
}

// releaseProviderHolds releases a workspace's work held on its own AI
// provider (provider_quota, needs_ai_key), after the workspace saved or
// removed a provider configuration, and starts the run of each stream it
// released. A run that meets the same refusal holds the work again. A server
// without convergence does nothing.
func (s *Server) releaseProviderHolds(ctx context.Context, workspaceID string) {
	s.releaseWaitingFiles(ctx, workspaceID)
	if s.convergence == nil || s.ConvergenceRunStore == nil || workspaceID == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	held, err := s.ConvergenceRunStore.WorkspaceHeldStreams(ctx, workspaceID, providerHoldReasons)
	if err != nil {
		slog.WarnContext(ctx, "convergence: listing work held on a workspace's AI provider failed", "error", err)
		return
	}
	for _, h := range held {
		s.convergence.releaseStream(ctx, h.ProjectID, h.Stream, h.Reason)
	}
}

// releaseWorkspaceBudgetHolds releases a workspace's work held on credits or
// quota, after a change to its balance: the drafts, unless the server has no
// convergence, and the files that wait to be read.
func (s *Server) releaseWorkspaceBudgetHolds(ctx context.Context, workspaceID string) {
	s.releaseWaitingFiles(ctx, workspaceID)
	if s.convergence == nil || workspaceID == "" {
		return
	}
	s.convergence.releaseBudgetHolds(context.WithoutCancel(ctx), workspaceID)
}

// releaseWaitingFiles queues the files of a workspace that wait to be read for
// names and terms, when the workspace may spend again (HeldExtractionReleaser). The
// worker does the same on a timer, so a failure is only logged.
func (s *Server) releaseWaitingFiles(ctx context.Context, workspaceID string) {
	if s.ExtractionJobStore == nil || s.ExtractionQueue == nil || s.QuotaStore == nil || workspaceID == "" {
		return
	}
	var providers jobs.WorkspaceProviderStore
	if s.ProviderStore != nil {
		providers = s.ProviderStore
	}
	releaser := jobs.NewHeldExtractionReleaser(s.ExtractionJobStore, s.QuotaStore, s.BillingHooks, providers, s.ExtractionQueue, 0)
	if releaser == nil {
		return
	}
	if _, err := releaser.ReleaseWorkspace(context.WithoutCancel(ctx), workspaceID); err != nil {
		slog.WarnContext(ctx, "extraction jobs: could not release the held files of a workspace", "error", err)
	}
}
