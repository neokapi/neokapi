package server

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
)

// An open task says that somebody was told about work that waits. While it is
// open the same work is not announced again (createReviewTasksForLocales,
// createSourceReviewTask), so a task closes by itself once nothing it was
// opened for waits, however that came about: a decision here, an approval a
// push brought, a text or a language that is gone, an archived project. A
// language in which nothing waits gets no task.
//
// A task about one change or one proposal closes with its decision
// (closeChangeSetReviewTasks, completeSourceProposalTasks), and here only when
// its project is archived.

// settleTasksGroup is the durable consumer group that closes a project's
// finished tasks after a change that can end what they wait for. Stable by
// design (see convergeOnPushGroup): the group's cursor is keyed by this name.
const settleTasksGroup = "task-settle"

// settlesTasks lists the events after which work can have ended without a
// decision on this server. A stream's drafting and checks are heard once, when
// it goes quiet.
var settlesTasks = map[platev.EventType]bool{
	platev.EventPushCompleted:                 true,
	platev.EventItemsRetired:                  true,
	platev.EventItemDeleted:                   true,
	platev.EventRecipeChanged:                 true,
	platev.EventStreamMerged:                  true,
	platev.EventStreamDeleted:                 true,
	platev.EventConvergenceActivitySummarized: true,
}

// subscribeTaskSettle closes a project's finished tasks after each event of
// settlesTasks. The handler always acknowledges: a task that could not be
// judged stays open, and the next event judges it again.
func (s *Server) subscribeTaskSettle() {
	if s.EventBus == nil || s.TaskStore == nil || s.ContentStore == nil {
		return
	}
	s.EventBus.SubscribeGroup(settleTasksGroup, func(ev platev.Event) error {
		if !settlesTasks[ev.Type] || ev.ProjectID == "" {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
		if err != nil || proj == nil {
			return nil //nolint:nilerr // a project that is gone has no work, and nobody is told about it
		}
		s.settleTasks(ctx, proj, ev.Actor)
		return nil
	})
}

// openTasks returns every open task of a project of the given types, or of any
// type when none is named.
func (s *Server) openTasks(ctx context.Context, proj *platstore.Project, types ...bstore.TaskType) ([]bstore.Task, error) {
	q := bstore.TaskQuery{
		WorkspaceID: proj.WorkspaceID, ProjectID: proj.ID, Limit: 500,
		Statuses: []string{string(bstore.TaskStatusOpen), string(bstore.TaskStatusInProgress)},
	}
	for _, t := range types {
		q.Types = append(q.Types, string(t))
	}
	var out []bstore.Task
	for {
		page, err := s.TaskStore.List(ctx, q)
		if err != nil {
			return nil, err
		}
		out = append(out, page.Tasks...)
		if page.NextCursor == "" {
			return out, nil
		}
		q.Cursor = page.NextCursor
	}
}

// settleTasks closes the open tasks of the project whose work is done, as
// completed by actor, or by the platform when nobody is named. A task it cannot
// judge stays open.
func (s *Server) settleTasks(ctx context.Context, proj *platstore.Project, actor string) {
	if s.TaskStore == nil || proj == nil {
		return
	}
	// The tasks are read before what waits. A task is written after the work it
	// is about, so the later read finds that work.
	open, err := s.openTasks(ctx, proj)
	if err != nil {
		slog.WarnContext(ctx, "tasks: could not list the open ones", "project", proj.ID, "error", err)
		return
	}
	waits := s.waitingWork(proj)
	for _, t := range open {
		if still, err := waits(ctx, &t); err != nil {
			slog.WarnContext(ctx, "tasks: could not tell whether the work of one is done; it stays open",
				"task", t.ID, "project", proj.ID, "error", err)
			continue
		} else if still {
			continue
		}
		if err := s.TaskStore.Complete(ctx, t.WorkspaceID, t.ID, cmp.Or(actor, "system")); err != nil {
			slog.WarnContext(ctx, "tasks: could not close a finished one", "task", t.ID, "error", err)
		}
	}
}

// waitingWork returns a test of whether anything a task of the project was
// opened for still waits. Each stream is read once however many tasks ask.
func (s *Server) waitingWork(proj *platstore.Project) func(context.Context, *bstore.Task) (bool, error) {
	var streams []string
	toReview, toDraft := map[string]map[string]int{}, map[string]map[string]int{}
	unsettled := map[string]bool{}
	return func(ctx context.Context, t *bstore.Task) (bool, error) {
		if proj.Archived {
			return false, nil
		}
		byLanguage := t.Type == bstore.TaskReview || t.Type == bstore.TaskTranslate
		source := t.Type == bstore.TaskSourceReview && t.Data["proposal_id"] == ""
		if !byLanguage && !source {
			return true, nil
		}
		if streams == nil {
			listed, err := s.ContentStore.ListStreams(ctx, proj.ID, false)
			if err != nil {
				return true, err
			}
			streams = []string{runStream("")}
			for _, st := range listed {
				streams = append(streams, runStream(st.Name))
			}
		}
		stream, locale := runStream(t.Stream), t.Data["locale"]
		if !slices.Contains(streams, stream) {
			return false, nil
		}
		// Without a target language nothing is drafted, so no source waits.
		if byLanguage && !slices.Contains(proj.TargetLanguages, model.LocaleID(locale)) || len(proj.TargetLanguages) == 0 {
			return false, nil
		}
		var err error
		switch {
		case source:
			waits, known := unsettled[stream]
			if !known {
				if waits, err = s.sourceUnsettled(ctx, proj.ID, stream); err != nil {
					return true, err
				}
				unsettled[stream] = waits
			}
			return waits, nil
		case t.Type == bstore.TaskReview:
			if toReview[stream] == nil {
				if toReview[stream], err = s.reviewsWaiting(ctx, proj, stream); err != nil {
					return true, err
				}
			}
			return toReview[stream][locale] > 0, nil
		default:
			if toDraft[stream] == nil {
				if toDraft[stream], err = s.draftsWaiting(ctx, proj, stream); err != nil {
					return true, err
				}
			}
			return toDraft[stream][locale] > 0, nil
		}
	}
}

// reviewsWaiting counts the translations of a stream that wait for a review, by
// language, as Review lists them. A store that cannot count them is walked,
// which finds at most one in each language.
func (s *Server) reviewsWaiting(ctx context.Context, proj *platstore.Project, stream string) (map[string]int, error) {
	if pager, ok := platstore.Capability[platstore.PendingReviewPager](s.ContentStore); ok {
		return pager.CountPendingReviewByLocale(ctx, platstore.PendingReviewQuery{ProjectID: proj.ID, Stream: stream})
	}
	pending, err := pendingReviewLocales(ctx, s.ContentStore, proj.ID, stream, proj.TargetLanguages)
	out := map[string]int{}
	for locale, waits := range pending {
		if waits {
			out[string(locale)] = 1
		}
	}
	return out, err
}

// draftsWaiting counts the texts of a stream that have no translation, or wait
// for another one, by language, as Home counts them.
func (s *Server) draftsWaiting(ctx context.Context, proj *platstore.Project, stream string) (map[string]int, error) {
	stats, err := s.shipDashboardStats(ctx, proj, stream, proj.WorkspaceID)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, l := range stats.LocaleStats {
		out[l.Locale] = l.TotalBlocks - l.TranslatedBlocks + l.StaleAwaitingDraftBlocks + l.RejectedAwaitingDraftBlocks
	}
	return out, nil
}

// sourceUnsettled reports whether drafting on a stream waits for its source, or
// has work a run has yet to look at or looks at now, which can wait for it
// again.
func (s *Server) sourceUnsettled(ctx context.Context, projectID, stream string) (bool, error) {
	if s.ConvergenceRunStore == nil {
		return false, nil
	}
	st, err := s.ConvergenceRunStore.StreamStateOf(ctx, projectID, stream, time.Now())
	if err != nil {
		return true, err
	}
	return st.Held[convergence.StallSourceNotReady] > 0 || st.Unread > 0 || st.Leased, nil
}
