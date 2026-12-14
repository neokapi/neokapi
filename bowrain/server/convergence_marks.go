package server

import (
	"context"
	"log/slog"
	"strings"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A change that needs machine work marks the needs-work set (markWork). The
// reconciler takes a stream with marks no derive has read, when its project
// converges on push (convergence_reconciler.go). Each derive reads the
// stream's marks (readWork), and a run that ends clears what it read
// (clearReadWork); a mark made after its last derive makes the stream a
// candidate again.

// markWork marks the needs-work set of the project's stream. A failure is
// logged: the change still opens or joins a view where it asks for one.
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
