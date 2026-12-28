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
// when a rule changes, when the review plan is counted again, and when somebody
// reads the plan of a project that was never checked, the server looks whether
// a text or a rule changed since the last check (jobs.ProjectCheck.Due) and
// starts one for what changed. The Overview and the review plan read what the
// last check counted. Only the main stream is checked this way.
//
// A changed rule starts no check of a project that waits until somebody starts a
// run (store.ConvergePolicyManual). Its next changed text does, or a person who
// asks.
// POST /:ws/:id/map/:ref/check checks every document by hand.

// sourceCheckOnPushGroup is the durable consumer group that starts the check of
// a project's source texts after a push and after a change of a rule. Stable by
// design (see convergeOnPushGroup): the group's cursor is keyed by this name.
const sourceCheckOnPushGroup = "source-check-on-push"

// sourceCheckRetry is how long after a check that failed the server starts none.
const sourceCheckRetry = time.Hour

// subscribeSourceCheck starts the check of a project's source texts after a push
// and after a change of the terms, the voice or the settings a check reads,
// whether or not anybody has opened its review plan. The handler always
// acknowledges: a check that could not start is logged, and the next change
// looks again.
func (s *Server) subscribeSourceCheck() {
	if s.EventBus == nil || s.ContentStore == nil {
		return
	}
	s.EventBus.SubscribeGroup(sourceCheckOnPushGroup, func(ev platev.Event) error {
		// Event-bus callback: the check outlives the request that published
		// the event, so no request context applies.
		ctx := context.Background()
		switch {
		case platev.ChangesStreamContent(ev):
			if proj := s.sourceOf(ctx, ev, ev.Data["stream"]); proj != nil {
				s.checkSourceWhenDue(ctx, proj, ev.Data["workspace_slug"])
			}
		case ev.Type == platev.EventRecipeChanged && changesVoice(ev):
			if proj := s.sourceOf(ctx, ev, platev.ParseRecipeChange(ev.Data).Stream); proj != nil && checkedOnItsOwn(proj) {
				s.checkSourceWhenDue(ctx, proj, ev.Data["workspace_slug"])
			}
		case ev.Type == platev.EventTermsChanged || changesVoice(ev):
			s.checkSourcesUnder(ctx, ev.WorkspaceID, ev.Data["workspace_slug"])
		}
		return nil
	})
}

// checkedOnItsOwn reports whether a changed rule may start a check of the
// project's source texts, as it may start the recheck of its translations.
func checkedOnItsOwn(proj *platstore.Project) bool {
	return platstore.NormalizeConvergePolicy(proj.ConvergePolicy) == platstore.ConvergePolicyOnPush
}

// sourceOf is the project an event changed the main stream of, or nil. An empty
// stream is the project's default one.
func (s *Server) sourceOf(ctx context.Context, ev platev.Event, stream string) *platstore.Project {
	if ev.ProjectID == "" {
		return nil
	}
	proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
	if err != nil || proj == nil {
		slog.WarnContext(ctx, "source check: could not load the project", "project", ev.ProjectID, "error", err)
		return nil
	}
	if pushedStream(stream, proj) != reviewInboxStream {
		return nil
	}
	return proj
}

// checkSourcesUnder starts a check of each project of a workspace that was
// checked before and is due, after a rule of the workspace changed. The number
// of statements for a project does not depend on how many documents it has.
func (s *Server) checkSourcesUnder(ctx context.Context, workspaceID, wsSlug string) {
	tallies, ok := platstore.ItemCheckTallies(s.ContentStore)
	if !ok || workspaceID == "" {
		return
	}
	projects, err := s.ContentStore.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "source check: could not list the workspace's projects", "workspace", workspaceID, "error", err)
		return
	}
	for _, proj := range projects {
		if !checkedOnItsOwn(proj) {
			continue
		}
		held, err := tallies.ListItemCheckTallies(ctx, proj.ID, reviewInboxStream)
		if err != nil {
			slog.WarnContext(ctx, "source check: could not read the last check", "project", proj.ID, "error", err)
			continue
		}
		if len(held) > 0 {
			s.checkSourceWhenDue(ctx, proj, wsSlug)
		}
	}
}

// checkSourceWhenDue starts a check of what changed in the project's source
// texts and the rules they are held to, when something did.
func (s *Server) checkSourceWhenDue(ctx context.Context, proj *platstore.Project, wsSlug string) {
	s.checkSourceWhen(ctx, proj, wsSlug, jobs.ProjectCheck.Due)
}

// checkSourceWhen starts a check when due says that the project needs one.
func (s *Server) checkSourceWhen(ctx context.Context, proj *platstore.Project, wsSlug string, due sourceCheckDue) {
	checks, ok := s.JobStore.(jobs.ProjectChecks)
	if !ok || s.JobQueue == nil || proj.WorkspaceID == "" || s.readOnly(ctx, proj.WorkspaceID) != nil {
		return
	}
	tallies, ok := platstore.ItemCheckTallies(s.ContentStore)
	if !ok {
		return
	}
	if err := s.startDueSourceCheck(ctx, checks, tallies, proj, wsSlug, due); err != nil {
		slog.WarnContext(ctx, "source check: could not start", "project", proj.ID, "error", err)
	}
}

// sourceCheckDue is the question a cause of a check asks: whether anything
// changed (jobs.ProjectCheck.Due), or a text did (jobs.ProjectCheck.TextsDue).
type sourceCheckDue func(jobs.ProjectCheck, context.Context) (bool, error)

func (s *Server) startDueSourceCheck(ctx context.Context, checks jobs.ProjectChecks, tallies platstore.ItemCheckTallyStore, proj *platstore.Project, wsSlug string, isDue sourceCheckDue) error {
	// A check that is running looks again before it ends.
	if active, err := checks.ActiveProjectCheck(ctx, proj.ID, reviewInboxStream); err != nil || active != "" {
		return err
	}
	failed, err := checks.ProjectCheckFailedSince(ctx, proj.WorkspaceID, proj.ID, reviewInboxStream, time.Now().Add(-sourceCheckRetry))
	if err != nil || failed {
		return err
	}
	wsSlug = s.workspaceSlug(ctx, wsSlug, proj.WorkspaceID)
	due, err := isDue(jobs.ProjectCheck{
		Binding: s.checkBinding(wsSlug), Tallies: tallies, ProjectID: proj.ID, Stream: reviewInboxStream,
	}, ctx)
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
