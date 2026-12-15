package server

import (
	"context"
	"slices"
	"strings"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/convergence"
)

// The consumers of a stream's activity events (#4398). The reconciler
// publishes them once per stream per quiet period (convergence_activity.go),
// so each consumer acts once for a burst of pushes rather than once per view.
// Each is a durable consumer group, handled by one instance per event.
//
//   - work.drafted creates the completion review tasks. The review plan's
//     settle pass (review_plan_autosettle.go) and the review deck sorter
//     (review_deck_sorter.go) follow it too.
//   - work.held with source_not_ready creates the source review tasks.
//   - item.converged, language.passed_check and language.fell_behind
//     announce the ship gates whose result changed.
//   - convergence.activity.summarized delivers to the forge (forge.go), and
//     files the feed entry (bowrain/event/activity_recorder.go).
const (
	reviewTasksGroup = "convergence-review-tasks"
	shipGatesGroup   = "convergence-ship-gates"
)

// subscribeConvergenceConsumers wires the review tasks and the ship gate
// announcements to the stream activity events.
func (s *Server) subscribeConvergenceConsumers() {
	if s.EventBus == nil || s.convergence == nil {
		return
	}
	s.EventBus.SubscribeGroup(reviewTasksGroup, s.handleConvergenceReviewTasks)
	s.EventBus.SubscribeGroup(shipGatesGroup, s.handleConvergenceShipGates)
}

// handleConvergenceReviewTasks creates the review tasks a quiet period asks
// for: translation review for the drafts it queued, source review for the
// work it held on unsettled source.
func (s *Server) handleConvergenceReviewTasks(ev platev.Event) error {
	if ev.ProjectID == "" {
		return nil
	}
	ctx := context.Background()
	switch ev.Type {
	case platev.EventWorkDrafted:
		s.convergence.createCompletionReviewTasks(ctx, ev.ProjectID, ev.Data["stream"], ev.Data["items"])
	case platev.EventWorkHeld:
		if slices.Contains(strings.Split(ev.Data["reasons"], ","), convergence.StallSourceNotReady) {
			s.convergence.createSourceReviewTasks(ctx, ev.ProjectID, ev.Data["stream"], ev.Data["blocked_on_source"])
		}
	}
	return nil
}

// handleConvergenceShipGates announces the ship gates whose result changed,
// once per summary (announcesShipGates).
func (s *Server) handleConvergenceShipGates(ev platev.Event) error {
	if ev.ProjectID == "" || !announcesShipGates(ev) {
		return nil
	}
	// A pull request's overlay announces nothing (announceShipGates), so
	// its ship states are not derived here either.
	if s.overlayStream(context.Background(), ev.ProjectID, ev.Data["stream"]) {
		return nil
	}
	s.announceShipGatesForProject(context.Background(), ev.ProjectID, ev.Data["stream"])
	return nil
}

// announcesShipGates reports whether the event is the one of its summary that
// announces the ship gates: item.converged, or, when no item converged, the
// first language event (language.passed_check before language.fell_behind).
func announcesShipGates(ev platev.Event) bool {
	switch ev.Type {
	case platev.EventItemConverged:
		return true
	case platev.EventLanguagePassedCheck, platev.EventLanguageFellBehind:
		if n := ev.Data["converged_count"]; n != "" && n != "0" {
			return false
		}
		return ev.Type == platev.EventLanguagePassedCheck || ev.Data["also_passed"] != "true"
	default:
		return false
	}
}
