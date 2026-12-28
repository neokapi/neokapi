package server

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/applink"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/mailer"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// The summons: how a submitted change-set reaches the people who must review it.
//
// Submitting a governed change-set flips a status and publishes
// changeset.submitted on the event bus, which reaches the audit chain and the
// SSE relay and stops there: the notification dispatcher resolves recipients
// from ev.ProjectID, which a workspace-scoped change-set does not carry.
//
// So the summons is computed here. On submit a change-set opens one review task
// in the workspace queue, notifies every eligible reviewer, and mails them; on
// approve, reject, abandon, or merge the task closes again.
//
// Separation of duties is the reason the reach is computed rather than assumed:
// HandleApproveChangeSet refuses the author, so a summons that reached only the
// author would be a summons to nobody. changeSetReviewers therefore returns the
// members who hold manage_voice — the approve/reject gate — minus the author.

// changeSetGroupKey groups the notifications that ask for a review of one
// change-set, so its decision marks them all read.
func changeSetGroupKey(changesetID string) string { return "changeset:" + changesetID }

// changeSetReviewers lists the workspace members eligible to review a governed
// change-set: those whose effective workspace permissions include manage_voice
// (the gate on approve and reject), excluding the authors of the
// change-set and its ops, whom separation of duties bars from reviewing their
// own work.
//
// Permissions resolve as ProjectAccessMiddleware's workspace-role fallback
// resolves them: a per-workspace role override when one is set, and the role
// default otherwise, without what the workspace's plan suspends. So the members
// summoned are the members the gate admits.
//
// The list is not narrowed by region, unlike the review queue. reviewersInView
// narrows it to the members who may read the change-set.
func (s *Server) changeSetReviewers(ctx context.Context, wsID string, authors []string) []string {
	if s.AuthStore == nil || wsID == "" {
		return nil
	}
	members, err := s.AuthStore.ListMembers(ctx, wsID)
	if err != nil {
		slog.WarnContext(ctx, "change-set summons: cannot list workspace members; no reviewer will be told",
			"workspace_id", wsID, "error", err)
		return nil
	}
	workspace, err := s.AuthStore.GetWorkspace(ctx, wsID)
	if err != nil {
		slog.WarnContext(ctx, "change-set summons: cannot read the workspace's plan; no reviewer will be told",
			"workspace_id", wsID, "error", err)
		return nil
	}
	var out []string
	for _, m := range members {
		if m == nil || m.UserID == "" || slices.Contains(authors, m.UserID) {
			continue
		}
		perms := s.workspaceRolePermissions(ctx, wsID, m.Role) &^ principal.Suspends(workspace.Plan, m.Role)
		if perms.Has(platauth.PermManageVoice) {
			out = append(out, m.UserID)
		}
	}
	return out
}

// workspaceRolePermissions resolves one workspace role's effective permissions,
// honouring a per-workspace override of the role's defaults. When the override
// cannot be read the role holds nothing, so a summons reaches no one the
// override may have excluded.
func (s *Server) workspaceRolePermissions(ctx context.Context, wsID string, role platauth.Role) platauth.Permission {
	if role == "" {
		return 0
	}
	perms, ok, err := s.AuthStore.GetWorkspaceRoleOverride(ctx, wsID, role)
	if err != nil {
		slog.WarnContext(ctx, "summons: cannot read the workspace role override; members with this role are not told",
			"workspace_id", wsID, "role", role, "error", err)
		return 0
	}
	if ok {
		return perms
	}
	return platauth.DefaultPermissionsForRole(role).Permissions
}

// summonChangeSetReviewers opens the review task for a submitted change-set and
// tells its eligible reviewers, over every channel the workspace has: the task
// queue, the notification store (and the live web socket behind it), and email.
//
// It is best-effort by design. The change-set is already in review by the time
// this runs; a task store that refuses the insert or a mailer that is not
// configured must not turn a successful submit into a failed request. Every
// failure is logged against the change-set so a missing summons is diagnosable.
func (s *Server) summonChangeSetReviewers(c *echo.Context, cs *knowledge.ChangeSet, opCount int, governed bool) {
	s.summonChangeSetReviewersIn(context.WithoutCancel(c.Request().Context()), c.Param("ws"), s.mailOrigin(c), cs, opCount, governed)
}

// summonChangeSetReviewersIn is summonChangeSetReviewers for a caller outside a
// request: the workspace slug, and what the review link in the mail starts with.
func (s *Server) summonChangeSetReviewersIn(ctx context.Context, wsSlug string, origin mailOrigin, cs *knowledge.ChangeSet, opCount int, governed bool) {
	if cs == nil {
		return
	}
	authors := []string{cs.CreatedBy}
	// Who may read a change-set whose operations cannot be read is not known.
	audience := knowledge.Audience{Unknown: true}
	ops, err := s.KnowledgeStore.ListOps(ctx, cs.WorkspaceID, cs.ID)
	if err == nil {
		for _, op := range ops {
			authors = append(authors, op.CreatedBy)
		}
		var known knowledge.Audience
		if known, err = s.changeSetAudience(ctx, wsSlug, cs, ops); err == nil {
			audience = known
		}
	}
	reviewers := s.changeSetReviewers(ctx, cs.WorkspaceID, authors)
	if err == nil {
		reviewers = s.whoApproves(ctx, cs.WorkspaceID, changeSetOpValues(ops), reviewers)
	}
	if err != nil {
		slog.WarnContext(ctx, "change-set summons: cannot read what the change-set names, so only members who may view every project are told",
			"workspace_id", cs.WorkspaceID, "change_set_id", cs.ID, "error", err)
	}
	reviewers = s.reviewersInView(ctx, cs.WorkspaceID, audience, reviewers)

	task := s.openChangeSetReviewTask(ctx, cs, audience, opCount, governed, reviewers)
	link := applink.ChangeSet(wsSlug, cs.ID)
	title := changeSetReviewTitle(cs, opCount)
	body := changeSetReviewBody(cs, opCount, governed)

	for _, userID := range reviewers {
		s.notifyChangeSetReviewer(ctx, userID, cs, task, title, body, link)
	}
	if len(reviewers) == 0 {
		// Not an error: a solo workspace has nobody but the author, and the task
		// still lands unassigned in the queue. Worth a line, because it is also
		// what a workspace with no manage_voice member other than the author
		// looks like, and that one is a configuration problem.
		slog.InfoContext(ctx, "change-set submitted with no eligible reviewer; the review task is unassigned",
			"workspace_id", cs.WorkspaceID, "change_set_id", cs.ID, "author", cs.CreatedBy)
		return
	}
	s.mailChangeSetReviewers(ctx, reviewers, cs, wsSlug, opCount, origin)
}

// openChangeSetReviewTask creates the workspace review task for a submitted
// change-set, assigned to the first eligible reviewer (or left unassigned when
// there is none, so the work is still visible in the queue). A change-set about
// one project files it there, and one about several is not named
// (knowledge.Audience.File). Data carries the change-set id so the decision path
// can find and close it.
func (s *Server) openChangeSetReviewTask(ctx context.Context, cs *knowledge.ChangeSet, audience knowledge.Audience, opCount int, governed bool, reviewers []string) *bstore.Task {
	if s.TaskStore == nil {
		return nil
	}
	var assignee string
	if len(reviewers) > 0 {
		assignee = reviewers[0]
	}
	priority := bstore.TaskPriorityNormal
	if governed {
		priority = bstore.TaskPriorityHigh
	}
	projectID, named := audience.File("")
	shown := *cs
	if !named {
		shown.Name, shown.Description = "", ""
	}
	task := &bstore.Task{
		WorkspaceID: cs.WorkspaceID,
		ProjectID:   projectID,
		Type:        bstore.TaskReviewTerms,
		Status:      bstore.TaskStatusOpen,
		Priority:    priority,
		Title:       changeSetReviewTitle(&shown, opCount),
		Description: changeSetReviewBody(&shown, opCount, governed),
		AssigneeID:  assignee,
		CreatedBy:   cs.CreatedBy,
		Data: map[string]string{
			"changeset_id": cs.ID,
			"op_count":     strconv.Itoa(opCount),
			"governed":     strconv.FormatBool(governed),
		},
	}
	if err := s.TaskStore.Create(ctx, task); err != nil {
		slog.ErrorContext(ctx, "change-set summons: failed to open the review task; the change-set is in review with nothing in the queue",
			"workspace_id", cs.WorkspaceID, "change_set_id", cs.ID, "error", err)
		return nil
	}
	return task
}

// notifyChangeSetReviewer persists and pushes one reviewer's notification.
func (s *Server) notifyChangeSetReviewer(ctx context.Context, userID string, cs *knowledge.ChangeSet, task *bstore.Task, title, body, link string) {
	if s.NotificationDispatcher == nil {
		return
	}
	n := bstore.Notification{
		UserID:   userID,
		Type:     bstore.NotificationReviewAssigned,
		Title:    title,
		Body:     body,
		LinkURL:  link,
		Category: string(bstore.CategoryTask),
		GroupKey: changeSetGroupKey(cs.ID),
		ActorID:  cs.CreatedBy,
		Priority: "normal",
	}
	if task != nil {
		n.TaskID = task.ID
	}
	s.NotificationDispatcher.DispatchToUsers(ctx, []string{userID}, n)
}

// mailChangeSetReviewers sends the review-request email to each reviewer who has
// not turned task email off for this workspace.
//
// Send-on-submit is the default: the task category ships with email enabled
// (store.DefaultPreferences), and a reviewer who wants no mail turns it off in
// notification preferences.
func (s *Server) mailChangeSetReviewers(ctx context.Context, reviewers []string, cs *knowledge.ChangeSet, wsSlug string, opCount int, origin mailOrigin) {
	if s.Mailer == nil || s.AuthStore == nil {
		return
	}
	reviewURL := origin.linkFor(ctx, "review-request email", applink.ChangeSet(wsSlug, cs.ID), "change_set_id", cs.ID)
	if reviewURL == "" {
		return
	}
	wsName := wsSlug
	if ws, err := s.AuthStore.GetWorkspace(ctx, cs.WorkspaceID); err == nil && ws != nil && ws.Name != "" {
		wsName = ws.Name
	}
	authorName := s.personInProse(ctx, cs.CreatedBy)

	for _, userID := range reviewers {
		if !s.PreferenceStore.WantsEmail(ctx, userID, cs.WorkspaceID, bstore.CategoryTask) {
			continue
		}
		u, err := s.AuthStore.GetUser(ctx, userID)
		if err != nil || u == nil || u.Email == "" {
			continue
		}
		data := mailer.ReviewRequestData{
			WorkspaceName: wsName,
			ChangeSetName: cs.Name,
			AuthorName:    authorName,
			ChangeCount:   pluralChanges(opCount),
			ReviewURL:     reviewURL,
			SettingsURL:   origin.link(applink.EmailSettings(wsSlug)),
		}
		if err := s.Mailer.SendReviewRequest(ctx, u.Email, u.Locale, data); err != nil {
			slog.WarnContext(ctx, "change-set summons: review-request email failed",
				"change_set_id", cs.ID, "user_id", userID, "error", err)
		}
	}
}

// closeChangeSetReviewTasks completes the open review task(s) for a change-set
// once it has been decided — approved, rejected, abandoned, or merged — so the
// queue empties when the work is done rather than accumulating decided reviews.
// It marks the request read in every reviewer's notifications too.
func (s *Server) closeChangeSetReviewTasks(ctx context.Context, wsID, changesetID, actor string) {
	if s.NotificationStore != nil && changesetID != "" {
		if err := s.NotificationStore.MarkReadByGroupKey(ctx, changeSetGroupKey(changesetID)); err != nil {
			slog.WarnContext(ctx, "change-set summons: cannot mark the review requests read",
				"workspace_id", wsID, "change_set_id", changesetID, "error", err)
		}
	}
	if s.TaskStore == nil || wsID == "" || changesetID == "" {
		return
	}
	res, err := s.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: wsID,
		Type:        string(bstore.TaskReviewTerms),
		Statuses:    []string{string(bstore.TaskStatusOpen), string(bstore.TaskStatusInProgress)},
		Limit:       500,
	})
	if err != nil {
		slog.WarnContext(ctx, "change-set summons: cannot list review tasks to close",
			"workspace_id", wsID, "change_set_id", changesetID, "error", err)
		return
	}
	completedBy := actor
	if completedBy == "" {
		completedBy = "system"
	}
	for _, t := range res.Tasks {
		if t.Data["changeset_id"] != changesetID {
			continue
		}
		if err := s.TaskStore.Complete(ctx, t.WorkspaceID, t.ID, completedBy); err != nil {
			slog.ErrorContext(ctx, "change-set summons: failed to close the review task; it stays open",
				"task", t.ID, "change_set_id", changesetID, "error", err)
		}
	}
}

// changeSetReviewTitle is the one line that has to carry the summons — in the
// task queue, in the notification list, and in the email subject.
func changeSetReviewTitle(cs *knowledge.ChangeSet, opCount int) string {
	return fmt.Sprintf("Review %s (%s)", quoteName(cs.Name), pluralChanges(opCount))
}

// changeSetReviewBody says who proposed the change and what kind it is.
func changeSetReviewBody(cs *knowledge.ChangeSet, opCount int, governed bool) string {
	kind := ""
	if governed {
		kind = "governed "
	}
	body := fmt.Sprintf("%d %schanges to the workspace terms are waiting for review.", opCount, kind)
	if opCount == 1 {
		body = fmt.Sprintf("1 %schange to the workspace terms is waiting for review.", kind)
	}
	if cs.Description != "" {
		body += " " + cs.Description
	}
	return body
}

// pluralChanges renders a change count as prose, singular at one.
func pluralChanges(n int) string {
	if n == 1 {
		return "1 change"
	}
	return fmt.Sprintf("%d changes", n)
}

// quoteName wraps a change-set name in quotes, or says what it is when there is
// no name to quote.
func quoteName(name string) string {
	if name == "" {
		return "a change-set"
	}
	return "“" + name + "”"
}
