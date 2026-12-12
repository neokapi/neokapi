package server

import (
	"context"
	"log/slog"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A push to an on-push project that finds a run of the project running joins
// that run and starts nothing. The run reads the pushed content on its next
// derive, but a push can land after the run's last derive: while the final
// derive reads the project, or between it and the run's end. Without a
// follow-up, that content would wait for the next push or a manual run.
//
// So a push is recorded before it starts or joins a run (recordPush), each
// derive marks the pushes recorded so far as read (markPushesDerived), and a
// run that has ended starts one follow-up run for a stream with a push no
// derive has read (startFollowUpRun). The project's one-run guard makes that
// one run however many pushes joined; a push after the run ended starts its
// own run, which the follow-up then joins.

// recordPush counts a completed push to the project's stream. A failure is
// logged: the push still starts or joins a run.
func (o *convergenceOrchestrator) recordPush(ctx context.Context, projectID, stream string) {
	store := o.server.ConvergenceRunStore
	if store == nil {
		return
	}
	if err := store.RecordPush(ctx, projectID, runStream(stream)); err != nil {
		slog.WarnContext(ctx, "convergence: recording a push failed", "project", projectID, "error", err)
	}
}

// markPushesDerived records that the run is about to derive its stream.
func (o *convergenceOrchestrator) markPushesDerived(ctx context.Context, run *bstore.ConvergenceRun) {
	store := o.server.ConvergenceRunStore
	if store == nil {
		return
	}
	if err := store.MarkPushesDerived(ctx, run.ProjectID, runStream(run.Stream)); err != nil {
		slog.WarnContext(ctx, "convergence: marking pushes derived failed", "run", run.ID, "error", err)
	}
}

// startFollowUpRun starts a run for the first of the project's streams that
// received a push no derive has read. That run, when it ends, starts the next.
// A run already running for the project is joined, and reads the push itself.
func (o *convergenceOrchestrator) startFollowUpRun(ctx context.Context, projectID string) {
	store := o.server.ConvergenceRunStore
	if store == nil {
		return
	}
	streams, err := store.StreamsWithUnderivedPushes(ctx, projectID)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading pushes no run has read failed", "project", projectID, "error", err)
		return
	}
	if len(streams) == 0 {
		return
	}
	// A project switched to manual since the push converges on demand only.
	if cs := o.server.ContentStore; cs != nil {
		proj, err := cs.GetProject(ctx, projectID)
		if err != nil || platstore.NormalizeConvergePolicy(proj.ConvergePolicy) != platstore.ConvergePolicyOnPush {
			return
		}
	}
	run, started, err := o.StartRun(ctx, projectID, streams[0], "push", nil)
	if err != nil {
		slog.WarnContext(ctx, "convergence: starting a follow-up run failed", "project", projectID, "error", err)
		return
	}
	if started {
		slog.InfoContext(ctx, "convergence: a push landed after the last derive; started a follow-up run",
			"project", projectID, "stream", streams[0], "run", run.ID)
	}
}
