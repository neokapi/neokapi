package server

import (
	"context"
	"log/slog"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/convergence"
)

// Held work (#4398). When a gate refuses to queue a draft, because the
// platform's AI service is out (StallAIUnavailable), the workspace is out of
// credits (StallNeedsCredits) or over its monthly AI quota
// (StallQuotaExceeded), the run holds the items and language it would have
// drafted with that reason, queues nothing, and parks. An item whose source is
// all below the translate_after level is held with source_not_ready. A held
// row starts no run, and a view of some items that ends while its stream
// holds work parks with the hold's reason.

// Releases. A release moves a stream's held rows back to needs_work and starts the
// stream's run:
//
//   - The outage monitor releases ai_unavailable work when the outage ends,
//     one stream per slot across the platform, main streams first and then
//     the newest marks (releaseOutageHolds).
//   - A change to a workspace's credits releases its needs_credits and
//     quota_exceeded work at once (releaseBudgetHolds), and every server
//     rechecks the held workspaces on a slow tick, which also catches a
//     monthly reset or a raised quota.
//   - A completed source review or an accepted source approval releases
//     the project's source_not_ready work (releaseSourceHolds).

// Marks. A mark on a held row (a push, a new language) returns it to needs_work
// too: the run it starts asks the gate again.

// triggerHoldReleased is the trigger of a run started by a release.
const triggerHoldReleased = "hold_released"

// budgetHoldReasons are the hold reasons a workspace's credits and quota
// release.
var budgetHoldReasons = []string{StallNeedsCredits, StallQuotaExceeded}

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
// open again. An empty workspaceID rechecks every workspace with such work.
func (o *convergenceOrchestrator) releaseBudgetHolds(ctx context.Context, workspaceID string) {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return
	}
	held, err := runs.HeldStreams(ctx, budgetHoldReasons, 0)
	if err != nil {
		slog.WarnContext(ctx, "convergence: listing work held on credits or quota failed", "error", err)
		return
	}
	type gate struct{ projectID, reason string }
	open := map[gate]bool{} // the gate is open for the project's work held for the reason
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
	switch reason {
	case StallNeedsCredits:
		providerConfigID, _ := s.translationJobProvider(ctx, proj)
		return !s.insufficientPlatformCredits(ctx, proj.WorkspaceID, providerConfigID)
	case StallQuotaExceeded:
		return !s.projectAIMetered(ctx, proj) || !s.overAIQuota(ctx, o.workspaceSlug(ctx, proj))
	}
	return false
}

// overAIQuota reports whether the workspace has used its monthly AI quota. A
// check that fails reports false, as the pre-check in createTranslationJobs
// does: the worker checks again.
func (s *Server) overAIQuota(ctx context.Context, wsSlug string) bool {
	if s.QuotaStore == nil {
		return false
	}
	remaining, err := s.QuotaStore.CheckQuota(ctx, wsSlug)
	if err != nil {
		slog.WarnContext(ctx, "reading the workspace's AI quota failed; treating it as available",
			"workspace", wsSlug, "error", err)
		return false
	}
	return remaining <= 0
}

// releaseStream moves the stream's work held for reason back to needs_work and
// starts the stream's run, or joins the one running, which reads the work at
// its next derive. It reports whether this call released anything: of several
// servers releasing the same stream, one does. A run that fails to start
// leaves the work unread, and the stream's next run or the startup path
// derives it.
func (o *convergenceOrchestrator) releaseStream(ctx context.Context, projectID, stream, reason string) bool {
	runs := o.server.ConvergenceRunStore
	n, err := runs.ReleaseHeld(ctx, projectID, stream, reason)
	if err != nil {
		slog.WarnContext(ctx, "convergence: releasing held work failed",
			"project", projectID, "stream", stream, "reason", reason, "error", err)
		return false
	}
	if n == 0 {
		return false
	}
	run, started, err := o.StartRun(context.WithoutCancel(ctx), projectID, stream, triggerHoldReleased, nil)
	if err != nil {
		slog.WarnContext(ctx, "convergence: starting the run for released work failed",
			"project", projectID, "stream", stream, "error", err)
		return true
	}
	slog.InfoContext(ctx, "convergence: released held work",
		"project", projectID, "stream", stream, "reason", reason, "rows", n, "run", run.ID, "started", started)
	return true
}

// releaseSourceHolds releases the project's work held on source after a
// source review completes or a source approval is accepted, and starts the
// run of each stream it released. The run settles the source again, so work
// whose source is still below the translate_after level is held again.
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

// releaseWorkspaceBudgetHolds releases a workspace's work held on credits or
// quota, after a change to its balance. A server without convergence does
// nothing.
func (s *Server) releaseWorkspaceBudgetHolds(ctx context.Context, workspaceID string) {
	if s.convergence == nil || workspaceID == "" {
		return
	}
	s.convergence.releaseBudgetHolds(context.WithoutCancel(ctx), workspaceID)
}
