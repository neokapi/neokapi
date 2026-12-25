package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// This file connects governed review and delivery (DECISIONS R11). Deciding the
// last pending review continues the loop straight through to delivery with no
// extra user action. A run that finds a rejected translation drafts it first,
// and the new draft waits for review:
//
//	decide last block ──▶ review.completed ──▶ check marks, rechecked
//	                                             ──▶ item.converged, main goes quiet
//	                                             ──▶ forge delivery (approved content)
//
// The helpers here are shared by the decide operations a stream's change
// service applies (streamDecisions) and the bulk approve-passing endpoint
// (HandleApprovePassing).

// targetApproved reports whether a block's target for a locale carries a review
// decision, established on the model.TargetStatus ladder. Governed
// delivery ships only these.
func targetApproved(b *model.Block, loc model.LocaleID) bool {
	t, ok := b.TargetEdition(loc)
	return ok && model.TargetStatus(t.Status).Rank() >= model.TargetStatusEstablished.Rank()
}

// rejectedAwaitingDraft reads the rejected translations that wait for a new
// draft, of the named blocks, or of the whole stream for nil. A store that
// keeps no rejections has none.
func rejectedAwaitingDraft(ctx context.Context, cs platstore.ContentStore, projectID, stream string, blockIDs []string) (map[platstore.TargetRef]bool, error) {
	ledger, ok := platstore.Capability[platstore.RejectionLedger](cs)
	if !ok {
		return nil, nil
	}
	return ledger.RejectedAwaitingDraft(ctx, projectID, stream, blockIDs)
}

// draftedSince holds the draft marks of a stream's translations. They say whether
// somebody has written a translation since a rejection that names no wording.
type draftedSince map[platstore.TranslationRef]string

// readDraftedSince reads the draft marks of a stream where one of decisions is a
// rejection that names no wording. No other decision needs them.
func readDraftedSince(ctx context.Context, cs platstore.ContentStore, projectID, stream string, decisions []venue.UnitDecision) (draftedSince, error) {
	ledger, ok := platstore.Capability[platstore.DecisionStore](cs)
	if !ok || !slices.ContainsFunc(decisions, func(d venue.UnitDecision) bool {
		return d.ReviewState == venue.ReviewStateRejected && d.Revision == ""
	}) {
		return nil, nil
	}
	drafts, err := ledger.ListDraftBases(ctx, projectID, stream)
	if err != nil {
		return nil, err
	}
	out := make(draftedSince, len(drafts))
	for _, d := range drafts {
		out[platstore.TranslationRef{ItemName: d.ItemName, Unit: d.Unit, Variant: d.Variant}] = d.Basis
	}
	return out, nil
}

// rejects reports whether d, the latest decision on the translation k of sb,
// rejects the wording it has now (platstore.RejectsTranslation).
func (m draftedSince) rejects(d venue.UnitDecision, sb *venue.StoredBlock, k model.EditionKey) bool {
	e, ok := sb.Block.Edition(k)
	mark := m[platstore.TranslationRef{ItemName: d.ItemName, Unit: d.Unit, Variant: d.Variant}]
	return ok && platstore.RejectsTranslation(d, k, e.Runs, platstore.BasisCurrent(mark, sb.SourceRevision))
}

// inForce reports whether d, the latest decision on the translation k of sb,
// still counts. One made on another wording than the present one doesn't. An
// approval that names no wording never does, and a rejection that names none
// does until somebody writes another translation.
//
// A decision can arrive from a checkout without the translation it was made on.
// There is no other wording while the server holds none.
func (m draftedSince) inForce(d venue.UnitDecision, sb *venue.StoredBlock, k model.EditionKey) bool {
	e, held := sb.Block.Edition(k)
	switch {
	case !held:
		return d.Revision != "" || d.ReviewState == venue.ReviewStateRejected
	case d.Revision == "":
		return m.rejects(d, sb, k)
	}
	return d.Revision == model.RunsRevision(k, e.Runs)
}

// rejections are the decisions of a stream that reject a translation.
type rejections struct {
	decisions map[platstore.TranslationRef]venue.UnitDecision
	marks     draftedSince
}

// readRejections reads the rejections of translations into locales. The ledger
// keeps the last decision on a translation, so one that was approved or taken
// back after its rejection isn't among them. A store that keeps no rejections
// has none.
func readRejections(ctx context.Context, cs platstore.ContentStore, projectID, stream string, locales []model.LocaleID) (rejections, error) {
	reader, ok := platstore.Capability[platstore.RejectionReader](cs)
	if !ok {
		return rejections{}, nil
	}
	var all []venue.UnitDecision
	for _, locale := range locales {
		decisions, err := reader.ListRejectedDecisions(ctx, projectID, stream, bstore.VariantKeyText(model.Variant(locale)))
		if err != nil {
			return rejections{}, fmt.Errorf("read the rejected translations into %s: %w", locale, err)
		}
		all = append(all, decisions...)
	}
	marks, err := readDraftedSince(ctx, cs, projectID, stream, all)
	if err != nil {
		return rejections{}, fmt.Errorf("read what was written after a rejection: %w", err)
	}
	out := rejections{decisions: make(map[platstore.TranslationRef]venue.UnitDecision, len(all)), marks: marks}
	for _, d := range all {
		out.decisions[platstore.TranslationRef{ItemName: d.ItemName, Unit: d.Unit, Variant: d.Variant}] = d
	}
	return out, nil
}

// reject reports whether one of them rejects the translation into locale of sb,
// a text of item, in the wording it has now.
func (r rejections) reject(item string, sb *venue.StoredBlock, locale model.LocaleID) bool {
	k := model.Variant(locale)
	d, ok := r.decisions[platstore.TranslationRef{ItemName: item, Unit: sb.SourceID, Variant: bstore.VariantKeyText(k)}]
	return ok && r.marks.rejects(d, sb, k)
}

// targetPendingReview reports whether a block's target for a locale is awaiting
// human review: it has committed, non-empty content that has not yet reached the
// established rung (i.e. draft or translated). An established target, or a
// block with no non-empty target for the locale, is not pending, and neither
// is one of rejected, which waits for a new draft (rejectedAwaitingDraft).
// This is the per-block "still needs a reviewer" predicate the review-loop
// continuation and the bulk approve-passing endpoint both key on.
func targetPendingReview(b *model.Block, loc model.LocaleID, rejected map[platstore.TargetRef]bool) bool {
	if b == nil || !b.Translatable {
		return false
	}
	if len(rejected) > 0 && rejected[platstore.TargetRef{BlockID: b.ID, Locale: bstore.VariantKeyText(model.Variant(loc))}] {
		return false
	}
	t, ok := b.TargetEdition(loc)
	// Presence is the shared run-aware predicate, matching
	// convergence.TargetState: a target whose only run is an inline code is
	// produced content. Read through TargetText() it flattened to "" and the unit
	// never entered the review queue, so no reviewer could ever approve it.
	if !ok || !model.RunsHaveContent(t.Runs) {
		return false
	}
	return model.TargetStatus(t.Status).Rank() < model.TargetStatusEstablished.Rank()
}

// pendingReviewLocales answers, for every locale asked about, whether the
// project still holds a translated target in it that waits for a reviewer.
//
// One walk answers for all of them: the loop needs the flag per touched locale
// (to close that locale's review tasks) and across every configured target (the
// completion gate), and asking twice would read the corpus twice. What is kept
// between batches is one bool per locale, so the memory is the batch.
func pendingReviewLocales(
	ctx context.Context,
	cs platstore.ContentStore,
	projectID, stream string,
	locales ...[]model.LocaleID,
) (map[model.LocaleID]bool, error) {
	want := map[model.LocaleID]bool{}
	for _, set := range locales {
		for _, loc := range set {
			want[loc] = false
		}
	}
	if len(want) == 0 {
		return want, nil
	}

	rejected, err := rejectedAwaitingDraft(ctx, cs, projectID, stream, nil)
	if err != nil {
		return nil, err
	}

	// Once every locale has been answered yes there is nothing left to learn,
	// and the walk stops rather than reading the rest of the corpus to confirm
	// what it already knows.
	remaining := len(want)
	err = platstore.EachBlockBatch(ctx, cs,
		platstore.BlockQuery{ProjectID: projectID, Stream: stream},
		platstore.DefaultBlockBatch,
		func(batch []*venue.StoredBlock) error {
			for _, sb := range batch {
				if sb == nil {
					continue
				}
				for loc, already := range want {
					if already || !targetPendingReview(sb.Block, loc, rejected) {
						continue
					}
					want[loc] = true
					remaining--
				}
				if remaining == 0 {
					return errWalkSatisfied
				}
			}
			return nil
		})
	if err != nil && !errors.Is(err, errWalkSatisfied) {
		return nil, err
	}
	return want, nil
}

// errWalkSatisfied ends a walk that has learned everything it came for. Not a
// failure: pendingReviewLocales swallows exactly this one.
var errWalkSatisfied = errors.New("walk satisfied")

// anyPending reports whether the project still has ANY translated-but-unreviewed
// target block for a configured target locale, the block-derived,
// assignment-independent definition of "pending review" that the review-session
// UI and the ship gate already reason about. It is the completion condition for
// the review loop: zero pending-review blocks means the loop can continue to
// delivery. Deriving it from block status (not the open-review-task count) keeps
// completion correct even when task creation is imperfect (e.g. a member-less
// project that only got unassigned/owner-routed tasks), and makes the UI queue
// and the completion trigger agree exactly.
func anyPending(pending map[model.LocaleID]bool, targets []model.LocaleID) bool {
	for _, loc := range targets {
		if pending[loc] {
			return true
		}
	}
	return false
}

// advanceReviewLoop continues governed review after at least one target is
// approved or rejected. touched identifies the locales the current request
// decided in.
// It closes tasks for touched locales with no pending blocks. When every
// configured locale has no pending review, it publishes review.completed to
// trigger convergence and delivery, and returns true.
//
// Completion is derived from block status, independently of task assignment.
// It returns false for projects without governed review or with pending blocks.
func (s *Server) advanceReviewLoop(ctx context.Context, proj *platstore.Project, stream string, touched []model.LocaleID, actor string) bool {
	if proj == nil || s.ContentStore == nil || s.EventBus == nil {
		return false
	}
	if !workflowReviewEnabled(proj) {
		return false
	}
	if len(touched) == 0 {
		return false
	}

	// Both questions below are folds over the corpus, "is anything still
	// pending for this locale", so the corpus is walked a batch at a time and
	// what survives each batch is a set of locale flags. Reading it whole is
	// what OOM-killed the server once; this runs on every approval, which is
	// the worst place to have kept doing it.
	pending, err := pendingReviewLocales(ctx, s.ContentStore, proj.ID, stream, touched, proj.TargetLanguages)
	if err != nil {
		slog.WarnContext(ctx, "review loop: load blocks failed", "project", proj.ID, "error", err)
		return false
	}

	// Human-routing layer (best-effort, not the completion gate): close the open
	// review task(s) for any touched locale whose review work is now done, so a
	// reviewer's "for you" queue clears as they finish rather than needing a
	// separate "complete task" click.
	if s.TaskStore != nil {
		seen := map[model.LocaleID]bool{}
		for _, loc := range touched {
			if seen[loc] {
				continue
			}
			seen[loc] = true
			if !pending[loc] {
				s.completeLocaleReviewTasks(ctx, proj, string(loc), actor)
			}
		}
	}

	// Completion gate (block-derived): continue the loop only when NO configured
	// target locale has a block still awaiting review.
	if anyPending(pending, proj.TargetLanguages) {
		return false
	}

	s.EventBus.Publish(platev.Event{
		ID:          id.New(),
		Type:        platev.EventReviewCompleted,
		Source:      "review",
		ProjectID:   proj.ID,
		WorkspaceID: proj.WorkspaceID,
		Actor:       actor,
		Timestamp:   time.Now().UTC(),
		Data:        map[string]string{"stream": stream},
	})
	slog.InfoContext(ctx, "review loop: project review queue emptied; continuing to delivery", "project", proj.ID)
	return true
}

// completeLocaleReviewTasks closes every open/in-progress review task for a
// project scoped to the given locale (the linkage createReviewTasks stamps in
// Data["locale"]), returning how many it completed. Marking review status is not
// itself a task action, so the loop closes the locale's task when the locale's
// review work is done rather than requiring a separate "complete task" click.
func (s *Server) completeLocaleReviewTasks(ctx context.Context, proj *platstore.Project, locale, actor string) int {
	res, err := s.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: proj.WorkspaceID,
		ProjectID:   proj.ID,
		Type:        string(bstore.TaskReview),
		Statuses:    []string{string(bstore.TaskStatusOpen), string(bstore.TaskStatusInProgress)},
		Limit:       500,
	})
	if err != nil {
		slog.WarnContext(ctx, "review loop: list open review tasks failed", "project", proj.ID, "error", err)
		return 0
	}
	completedBy := actor
	if completedBy == "" {
		completedBy = "system"
	}
	n := 0
	for _, t := range res.Tasks {
		if t.Data["locale"] != locale {
			continue
		}
		if err := s.TaskStore.Complete(ctx, t.WorkspaceID, t.ID, completedBy); err != nil {
			slog.WarnContext(ctx, "review loop: complete review task failed", "task", t.ID, "error", err)
			continue
		}
		n++
	}
	return n
}

// reviewCompletionGroup is the durable consumer-group name for the review →
// delivery continuation. Stable by design (see convergeOnPushGroup): the group's
// resume position on the Redis bus is keyed by this name.
const reviewCompletionGroup = "review-completion"

// subscribeReviewCompletion wires the second half of the governed review loop.
// When a project's open review queue empties, review.completed fires and this
// starts a completing convergence run, so the approved content reaches delivery
// with no further action.
//
// A dropped review.completed would strand approved content, so the trigger is
// a durable consumer group: its position survives restarts and one instance
// handles each event.
//
// The loop cannot repeat itself. The completing run finds every block
// approved, runs no production pass and converges, and a run with no pass
// opens no review task (createCompletionReviewTasks), so review.completed is
// not published again. A redelivered review.completed starts nothing, because
// the start is claimed by event id. A stream has one open view, so two events
// racing a live run join it.
func (s *Server) subscribeReviewCompletion() {
	if s.EventBus == nil || s.convergence == nil {
		return
	}
	//
	// The one failure returned is a claim that could not be taken, so the
	// event is delivered again with no run started.
	s.EventBus.SubscribeGroup(reviewCompletionGroup, func(ev platev.Event) error {
		if ev.Type != platev.EventReviewCompleted {
			return nil // group handlers see every event; only review completions matter here
		}
		return s.startReviewCompletionRun(ev)
	})
}

// startReviewCompletionRun starts the completing convergence run for a project
// whose review queue just emptied. Unlike the on-push trigger it does NOT gate
// on the project's converge policy: review completion is itself the signal to
// finish and deliver, so even a manual-policy governed project ships its
// approved content. The run outlives the request that approved the last block,
// so a fresh background context is correct here (matching startOnPushRun).
//
// The view rechecks the items the review approved: each approval marked its
// item and language with a read check mark (content_changes_decide.go).
func (s *Server) startReviewCompletionRun(ev platev.Event) error {
	if ev.ProjectID == "" || s.convergence == nil {
		return nil
	}
	return s.actOnce(reviewCompletionGroup, ev, func() error {
		slog.Info("review loop: starting completing convergence run", "project", ev.ProjectID)
		_, _, err := s.convergence.StartRun(context.Background(), ev.ProjectID, ev.Data["stream"], "review", nil)
		if err != nil {
			slog.Warn("review loop: completing run start failed", "project", ev.ProjectID, "error", err)
		}
		return event.ClassError("start_run", err)
	})
}
