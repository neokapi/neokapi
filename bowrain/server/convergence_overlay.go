package server

import (
	"context"
	"log/slog"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/convergence"
)

// An overlay (#4487) is worked like any stream, with one
// difference: nothing in it is drafted with AI. A view's first production
// pass for a language queues the jobs that recycle what content memory holds
// (the worker calls no provider on an overlay), and the derive after it
// checks what they wrote. What recycling left owing is held with
// drafting_off: it costs no attempt, never needs a person, and stays held
// until the next preview marks the item again.

// StallDraftingOff is the stall reason of an overlay's view whose work only a
// draft could answer. It is platform-only, like the budget reasons: the wire
// value is carried on run events and persisted on run rows and work rows.
const StallDraftingOff convergence.StallReason = "drafting_off"

// errStallDraftingOff parks an overlay's view on the work recycling left.
var errStallDraftingOff = &stallError{
	reason:  StallDraftingOff,
	message: "this overlay drafts nothing with AI. Content memory recycled the translations it has; the rest is translated once the change reaches main, or once a member turns drafting on",
	hold:    true,
}

// overlayPass reports whether the stream is an overlay whose drafting is
// off. On such an overlay a view
// recycles once per language: the first pass goes ahead with recycle-only
// jobs, and a later one holds the items it would draft and returns
// errStallDraftingOff. When the first pass fills nothing new the loop ends
// without a later one, and holdRecycled holds them instead.
func (o *convergenceOrchestrator) overlayPass(ctx context.Context, projectID, stream, runID, locale string, items []string) (bool, error) {
	overlay, err := jobs.DraftsNothing(ctx, o.server.ContentStore, projectID, runStream(stream))
	if err != nil || !overlay {
		return false, err
	}
	key := recycledKey{runID: runID, locale: locale}
	o.mu.Lock()
	_, again := o.recycled[key]
	if !again {
		if o.recycled == nil {
			o.recycled = map[recycledKey][]string{}
		}
		o.recycled[key] = slices.Clone(items)
	}
	o.mu.Unlock()
	if !again {
		return true, nil
	}
	o.holdWork(ctx, projectID, stream, locale, items, StallDraftingOff)
	return true, errStallDraftingOff
}

// holdRecycled holds with drafting_off the items an overlay's view recycled,
// for a view the loop ended before a later pass could hold them: one whose
// recycling filled nothing new. It reports whether the view recycled any. The
// view's end clears the rows its last derive found current.
func (o *convergenceOrchestrator) holdRecycled(ctx context.Context, projectID, stream, runID string) bool {
	o.mu.Lock()
	held := map[string][]string{}
	for key, items := range o.recycled {
		if key.runID == runID {
			held[key.locale] = items
		}
	}
	o.mu.Unlock()
	for locale, items := range held {
		o.holdWork(ctx, projectID, stream, locale, items, StallDraftingOff)
	}
	return len(held) > 0
}

// forgetRecycled frees what overlayPass recorded for a view that ended.
func (o *convergenceOrchestrator) forgetRecycled(runID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for key := range o.recycled {
		if key.runID == runID {
			delete(o.recycled, key)
		}
	}
}

// recycledKey names one view's language in convergenceOrchestrator.recycled.
type recycledKey struct{ runID, locale string }

// convergesOnPush reports whether a push to the project's stream starts the
// loop. A project's convergence policy governs drafting, so a manual project
// converges nothing on a push, except in an overlay, which
// drafts nothing and is still recycled and checked.
func (s *Server) convergesOnPush(ctx context.Context, proj *platstore.Project, stream string) bool {
	if proj == nil {
		return false
	}
	if platstore.NormalizeConvergePolicy(proj.ConvergePolicy) == platstore.ConvergePolicyOnPush {
		return true
	}
	return s.overlayStream(ctx, proj.ID, stream)
}

// overlayStream reports whether a project's stream is an
// overlay. A stream that cannot be read is logged and counted as none.
func (s *Server) overlayStream(ctx context.Context, projectID, stream string) bool {
	overlay, err := jobs.IsOverlayStream(ctx, s.ContentStore, projectID, runStream(stream))
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the stream's kind failed", "project", projectID, "stream", stream, "error", err)
	}
	return overlay
}
