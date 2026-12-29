package server

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/id"
)

// shipGatesOnPushGroup is the durable consumer group that announces a project's
// quality gates once a push has landed.
const shipGatesOnPushGroup = "ship-gates-on-push"

// shipInputsChanged is called by every write that changes what a project's ship
// states are derived from: block content and targets, review decisions, and a
// landed push. It announces the gates whose result the write changed. Reads
// derive ship states and never announce, so a gate event follows the change that
// moved the gate, whoever reads next. The dashboard's counts need no notice: each
// read compares them with what the database holds (shipDashboardStats).
//
// A pass some minutes later records what the voice scores add up to by then.
func (s *Server) shipInputsChanged(ctx context.Context, projectID, stream string) {
	s.announceShipGatesForProject(context.WithoutCancel(ctx), projectID, stream)
	if s.shipJudge != nil {
		s.shipJudge.later(projectID, runStream(stream), shipJudgeAfterEdit)
	}
}

// subscribeShipGatesOnPush announces the gates a landed push changed. The worker
// applies a push and publishes the event that announces it (ChangesStreamContent) once its content is stored, so
// the server derives the pushed stream's ship states from that event. The
// handler always acknowledges: an announcement that fails is logged, and the
// next write to the project announces again.
func (s *Server) subscribeShipGatesOnPush() {
	if s.EventBus == nil {
		return
	}
	s.EventBus.SubscribeGroup(shipGatesOnPushGroup, func(ev platev.Event) error {
		if !platev.ChangesStreamContent(ev) || ev.ProjectID == "" || s.ContentStore == nil {
			return nil
		}
		// Event-bus callback: the announcement outlives the request that
		// published the event, so no request context applies.
		ctx := context.Background()
		proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
		if err != nil || proj == nil {
			slog.WarnContext(ctx, "ship gate: could not load the pushed project to announce its gates", "project", ev.ProjectID, "error", err)
			return nil
		}
		s.shipInputsChanged(ctx, proj.ID, pushedStream(ev.Data["stream"], proj))
		return nil
	})
}

// announceShipGates publishes the quality gate events for a project's derived
// ship states. For each target language it reads the gates the derivation
// evaluated (LocaleTranslationStats.ShipGates, set by store.EvaluateShipState)
// and asks the content store's failure record whether each result is news. An
// unmet gate publishes quality.gate.fail when it opens a failure or changes an
// open one's not-checked flag. A met gate publishes quality.gate.pass when it
// clears an announced failure. The record makes a repeated derivation announce
// nothing, so this runs after every write that changes a ship state's inputs
// (shipInputsChanged) and when a convergence run ends. No read calls it.
//
// A language with translations no pass has judged yet announces nothing of its
// checks and terms, and an overlay with one is not reported: the pass announces
// them when it ends (shipJudge).
//
// Translations that fail because the checks changed, and not the project,
// announce nothing (LocaleTranslationStats.FoundByNewChecks). The checks gate of
// a language is announced when another translation fails.
//
// Only project-wide language scopes are announced. A store that keeps no failure
// record cannot tell a change from a repeat, and announces nothing. A result that
// cannot be recorded is logged and its event is skipped, so a write never fails
// over an announcement. Neither does it when the stream cannot be read: nothing is
// announced or recorded, and the next derivation announces what is still news.
func (s *Server) announceShipGates(ctx context.Context, proj *store.Project, stream string, stats *store.TranslationDashboardStats) {
	if proj == nil || stats == nil {
		return
	}
	stream = runStream(stream)
	// An overlay shows its ship states where it came from, such as a pull
	// request's check (#4487): no quality.gate event, so no notification,
	// automation or feed entry, and no failure record to clear later.
	st, err := s.overlayRow(ctx, proj.ID, stream)
	if err != nil {
		slog.WarnContext(ctx, "ship gate: the stream could not be read, so its gates are not announced",
			"project", proj.ID, "stream", stream, "error", err)
		return
	}
	if st != nil {
		if !slices.ContainsFunc(stats.LocaleStats, shipUndecided) {
			s.reportOverlay(ctx, proj, st, stats)
		}
		return
	}
	if s.EventBus == nil {
		return
	}
	failures, ok := store.ShipGateFailures(s.ContentStore)
	if !ok {
		return
	}
	slug := s.workspaceSlug(ctx, "", proj.WorkspaceID)

	for _, ls := range stats.LocaleStats {
		undecided := shipUndecided(ls)
		for _, g := range ls.ShipGates {
			if undecided && (g.Gate == store.ShipGateNameChecks || g.Gate == store.ShipGateNameTerms) {
				continue
			}
			if g.Gate == store.ShipGateNameChecks && !g.Met && !g.NotChecked && g.Actual == ls.FoundByNewChecks {
				continue
			}
			var news bool
			var err error
			if g.Met {
				news, err = failures.CloseShipGateFailure(ctx, proj.ID, stream, ls.Locale, g.Gate)
			} else {
				news, err = failures.OpenShipGateFailure(ctx, store.ShipGateFailure{
					ProjectID: proj.ID, Stream: stream, Locale: ls.Locale, Gate: g.Gate,
					NotChecked: g.NotChecked, Actual: g.Actual, Required: g.Required,
				})
			}
			if err != nil {
				slog.WarnContext(ctx, "ship gate: could not record a gate result, so its event is not published",
					"project", proj.ID, "stream", stream, "locale", ls.Locale, "gate", g.Gate, "error", err)
				continue
			}
			if !news {
				continue
			}
			ev := platev.Event{
				ID:        id.New(),
				Type:      platev.EventQualityGateFail,
				Source:    "ship_gate",
				ProjectID: proj.ID,
				Timestamp: time.Now().UTC(),
				Data: map[string]string{
					"workspace_id":   proj.WorkspaceID,
					"workspace_slug": slug,
					"stream":         stream,
					"locale":         ls.Locale,
					"gate_name":      g.Gate,
					"actual":         strconv.Itoa(g.Actual),
					"required":       strconv.Itoa(g.Required),
					"not_checked":    strconv.FormatBool(g.NotChecked),
					"ship_state":     string(ls.ShipState),
				},
			}
			if g.Met {
				ev.Type = platev.EventQualityGatePass
			}
			s.EventBus.Publish(ev)
		}
	}
}

// announceShipGatesForProject derives a project's ship states on a stream and
// announces what changed. It serves a caller that holds no dashboard stats: a
// write that changed the project, or a convergence run that has just finished.
func (s *Server) announceShipGatesForProject(ctx context.Context, projectID, stream string) {
	if s.ContentStore == nil {
		return
	}
	// Gates are announced only with a bus and a failure record; an overlay's
	// state is reported to its origin without either.
	if _, ok := store.ShipGateFailures(s.ContentStore); !ok || s.EventBus == nil {
		st, err := s.overlayRow(ctx, projectID, runStream(stream))
		if err != nil {
			slog.WarnContext(ctx, "ship gate: the stream could not be read, so its state is not reported",
				"project", projectID, "stream", stream, "error", err)
		}
		if st == nil {
			return
		}
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil || proj == nil {
		slog.WarnContext(ctx, "ship gate: could not load the project to announce its gates", "project", projectID, "error", err)
		return
	}
	stream = runStream(stream)
	stats, err := s.shipDashboardStats(ctx, proj, stream, proj.WorkspaceID)
	if err != nil {
		slog.WarnContext(ctx, "ship gate: could not derive the project's ship states", "project", projectID, "error", err)
		return
	}
	s.announceShipGates(ctx, proj, stream, stats)
}
