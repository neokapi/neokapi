package server

import (
	"context"
	"log/slog"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A push that finds a run of its stream running joins that run. A push can
// land after the run's last derive, so each push is recorded (recordPush),
// each derive marks the recorded pushes read (markPushesDerived), and a run
// that ends starts a follow-up run for each stream with an unread push
// (startFollowUpRun), main first. The stream's one-run guard keeps that to one
// run per stream.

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

// startFollowUpRun starts a run for each of the project's streams that
// received a push no derive has read, main first. A run already running on a
// stream is joined, and reads the push itself.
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
	for _, stream := range streams {
		run, started, err := o.StartRun(ctx, projectID, stream, "push", nil)
		if err != nil {
			slog.WarnContext(ctx, "convergence: starting a follow-up run failed",
				"project", projectID, "stream", stream, "error", err)
			continue
		}
		if started {
			slog.InfoContext(ctx, "convergence: a push landed after the last derive; started a follow-up run",
				"project", projectID, "stream", stream, "run", run.ID)
		}
	}
}
