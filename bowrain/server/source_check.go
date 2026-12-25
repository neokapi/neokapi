package server

import (
	"context"
	"log/slog"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
)

// The check of a project's source texts starts on its own. When a push lands,
// when the review plan is counted again, which every change to a project's
// texts or a workspace's rules leads to, and when somebody reads the plan of a
// project that was never checked, the server looks whether a text or a rule
// changed since the last check (jobs.ProjectCheck.Due) and starts one for what
// changed. Only the main stream is checked this way.
// POST /:ws/:id/map/:ref/check checks every document by hand.

// sourceCheckOnPushGroup is the durable consumer group that starts the check of
// a pushed project's source texts. Stable by design (see convergeOnPushGroup):
// the group's cursor is keyed by this name.
const sourceCheckOnPushGroup = "source-check-on-push"

// sourceCheckRetry is how long after a check that failed the server starts none.
const sourceCheckRetry = time.Hour

// subscribeSourceCheckOnPush starts the check of a project's source texts after
// a push, whether or not anybody has opened its review plan. The handler always
// acknowledges: a check that could not start is logged, and the next change
// looks again.
func (s *Server) subscribeSourceCheckOnPush() {
	if s.EventBus == nil || s.ContentStore == nil {
		return
	}
	s.EventBus.SubscribeGroup(sourceCheckOnPushGroup, func(ev platev.Event) error {
		if !platev.ChangesStreamContent(ev) || ev.ProjectID == "" {
			return nil
		}
		// Event-bus callback: the check outlives the push that published the
		// event, so no request context applies.
		ctx := context.Background()
		proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
		if err != nil || proj == nil {
			slog.WarnContext(ctx, "source check: could not load the pushed project", "project", ev.ProjectID, "error", err)
			return nil
		}
		if pushedStream(ev.Data["stream"], proj) == reviewInboxStream {
			s.checkSourceWhenDue(ctx, proj, ev.Data["workspace_slug"])
		}
		return nil
	})
}

// checkSourceWhenDue starts a check of what changed in the project's source
// texts and the rules they are held to, when something did.
func (s *Server) checkSourceWhenDue(ctx context.Context, proj *platstore.Project, wsSlug string) {
	checks, ok := s.JobStore.(jobs.ProjectChecks)
	if !ok || s.JobQueue == nil || proj.WorkspaceID == "" {
		return
	}
	tallies, ok := platstore.ItemCheckTallies(s.ContentStore)
	if !ok {
		return
	}
	if err := s.startDueSourceCheck(ctx, checks, tallies, proj, wsSlug); err != nil {
		slog.WarnContext(ctx, "source check: could not start", "project", proj.ID, "error", err)
	}
}

func (s *Server) startDueSourceCheck(ctx context.Context, checks jobs.ProjectChecks, tallies platstore.ItemCheckTallyStore, proj *platstore.Project, wsSlug string) error {
	// A check that is running looks again before it ends.
	if active, err := checks.ActiveProjectCheck(ctx, proj.ID, reviewInboxStream); err != nil || active != "" {
		return err
	}
	failed, err := checks.ProjectCheckFailedSince(ctx, proj.WorkspaceID, proj.ID, reviewInboxStream, time.Now().Add(-sourceCheckRetry))
	if err != nil || failed {
		return err
	}
	wsSlug = s.workspaceSlug(ctx, wsSlug, proj.WorkspaceID)
	due, err := jobs.ProjectCheck{
		Binding: s.checkBinding(wsSlug), Tallies: tallies, ProjectID: proj.ID, Stream: reviewInboxStream,
	}.Due(ctx)
	if err != nil || !due {
		return err
	}
	_, _, err = s.startProjectCheck(ctx, jobs.NewProjectCheckJob(proj.WorkspaceID, wsSlug, proj.ID, reviewInboxStream, ""))
	return err
}

// startProjectCheck stores a check of a stream and hands it to the worker. While
// another one of the stream is queued or running it returns that one's id and
// false.
func (s *Server) startProjectCheck(ctx context.Context, job *jobs.TranslationJob) (string, bool, error) {
	id, created := job.ID, true
	var err error
	if checks, ok := s.JobStore.(jobs.ProjectChecks); ok {
		id, created, err = checks.CreateProjectCheck(ctx, job)
	} else {
		err = s.JobStore.CreateJob(ctx, job)
	}
	if err != nil || !created {
		return id, false, err
	}
	return id, true, s.JobQueue.Enqueue(ctx, id)
}

// sourceCheckRunning reports whether a check of a stream's source texts is
// queued or running.
func (s *Server) sourceCheckRunning(ctx context.Context, projectID, stream string) (bool, error) {
	checks, ok := s.JobStore.(jobs.ProjectChecks)
	if !ok {
		return false, nil
	}
	id, err := checks.ActiveProjectCheck(ctx, projectID, stream)
	return id != "", err
}
