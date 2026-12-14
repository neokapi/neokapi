package server

import (
	"context"
	"log/slog"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A change that needs machine work marks the needs-work set (markWork) before
// it starts or joins a run. Each derive reads the stream's marks (readWork),
// and a run that ends clears what it read (clearReadWork) and starts a
// follow-up run for each stream with a mark no derive has read
// (startFollowUpRun), main first. The stream's one-run guard keeps that to
// one run per stream.

// markWork marks the needs-work set of the project's stream. A failure is
// logged: the change still starts or joins a run.
func (o *convergenceOrchestrator) markWork(ctx context.Context, projectID, stream string, marks ...bstore.WorkMark) {
	store := o.server.ConvergenceRunStore
	if store == nil {
		return
	}
	if err := store.MarkWork(ctx, projectID, stream, marks); err != nil {
		slog.WarnContext(ctx, "convergence: marking work failed", "project", projectID, "stream", stream, "error", err)
	}
}

// pushWork is the work a push event marks: each item it changed in every
// language, every item when it names none (a forge ingest), or every item in
// each language a project update added.
func pushWork(data map[string]string) []bstore.WorkMark {
	if added := data["new_locales"]; added != "" {
		var marks []bstore.WorkMark
		for l := range strings.SplitSeq(added, ",") {
			if l = strings.TrimSpace(l); l != "" {
				marks = append(marks, bstore.WorkMark{Locale: l, Kind: bstore.WorkDraft})
			}
		}
		return marks
	}
	var marks []bstore.WorkMark
	for item := range strings.SplitSeq(data["items"], ",") {
		if item = strings.TrimSpace(item); item != "" {
			marks = append(marks, bstore.WorkMark{Item: item, Kind: bstore.WorkDraft, Source: true})
		}
	}
	if len(marks) == 0 {
		return []bstore.WorkMark{{Kind: bstore.WorkDraft, Source: true}}
	}
	return marks
}

// readWork records that the run is about to derive its stream.
func (o *convergenceOrchestrator) readWork(ctx context.Context, run *bstore.ConvergenceRun) {
	store := o.server.ConvergenceRunStore
	if store == nil {
		return
	}
	if err := store.ReadWork(ctx, run.ProjectID, runStream(run.Stream)); err != nil {
		slog.WarnContext(ctx, "convergence: reading the needs-work set failed", "run", run.ID, "error", err)
	}
}

// clearReadWork deletes the work the run read and no mark has changed since.
// A failure leaves the rows read: the next run of the stream reads and clears
// them.
func (o *convergenceOrchestrator) clearReadWork(ctx context.Context, run *bstore.ConvergenceRun) {
	store := o.server.ConvergenceRunStore
	if store == nil {
		return
	}
	if err := store.ClearReadWork(ctx, run.ProjectID, runStream(run.Stream)); err != nil {
		slog.WarnContext(ctx, "convergence: clearing the work a run read failed", "run", run.ID, "error", err)
	}
}

// startFollowUpRun starts a run for each of the project's streams with work
// no derive has read, main first. A run already running on a stream is
// joined, and reads the work itself.
func (o *convergenceOrchestrator) startFollowUpRun(ctx context.Context, projectID string) {
	store := o.server.ConvergenceRunStore
	if store == nil {
		return
	}
	streams, err := store.StreamsWithUnreadWork(ctx, projectID)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading work no run has read failed", "project", projectID, "error", err)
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
			slog.InfoContext(ctx, "convergence: work was marked after the last derive; started a follow-up run",
				"project", projectID, "stream", stream, "run", run.ID)
		}
	}
}
