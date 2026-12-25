package server

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/neokapi/neokapi/bowrain/applink"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// The source-review summons: how a source change that needs a decision reaches
// the people entitled to make it.
//
// A reviewer's proposed source change (handlers_source_proposals.go) and a run
// held below the translate_after level (createSourceReviewTask) both open a
// source-review task and tell every entitled member, so one absent member
// cannot leave the source unsettled.
//
// The reach is every member whose effective permissions on the project, as
// the principal resolver computes them, include PermEditSource and
// PermViewContent. One task goes to the first of them, or stays unassigned in
// the queue; each of them gets a notification.

// sourceOwners lists the users who may edit a project's source content, in a
// stable order (workspace roster first). It returns nil when nobody qualifies,
// and the task still lands in the queue.
func (s *Server) sourceOwners(ctx context.Context, proj *platstore.Project) []string {
	if s.AuthStore == nil || proj == nil || proj.ID == "" {
		return nil
	}
	var out []string
	considered := map[string]bool{}
	consider := func(userID string, role platauth.Role) {
		if userID == "" || considered[userID] {
			return
		}
		considered[userID] = true
		// The summons names the content, so it goes only to someone who
		// may also see it.
		perms := s.projectPermissionsFor(ctx, proj, userID, role)
		if perms.Has(platauth.PermEditSource) && perms.Has(platauth.PermViewContent) {
			out = append(out, userID)
		}
	}

	if proj.WorkspaceID != "" {
		members, err := s.AuthStore.ListMembers(ctx, proj.WorkspaceID)
		if err != nil {
			slog.WarnContext(ctx, "source summons: cannot list workspace members; the reach falls back to project membership",
				"workspace_id", proj.WorkspaceID, "project", proj.ID, "error", err)
		}
		for _, m := range members {
			if m == nil {
				continue
			}
			consider(m.UserID, m.Role)
		}
	}

	// A project membership can name someone the workspace roster does not (a
	// guest bound to a single project), so the reach is the union of both
	// membership tables rather than whichever one happens to be populated.
	pms, err := s.AuthStore.ListProjectMembers(ctx, proj.ID)
	if err != nil {
		slog.WarnContext(ctx, "source summons: cannot list project members",
			"project", proj.ID, "error", err)
		return out
	}
	for _, pm := range pms {
		if pm == nil {
			continue
		}
		consider(pm.UserID, "")
	}
	return out
}

// projectPermissionsFor is one user's effective permissions on a project, as
// the principal resolver answers them for a request: the explicit project
// membership or group binding, else the workspace role with its override, less
// the deny rules that apply. A read that fails leaves the user out of the
// summons, so a deny rule nobody could read tells no one about the content.
func (s *Server) projectPermissionsFor(ctx context.Context, proj *platstore.Project, userID string, wsRole platauth.Role) platauth.Permission {
	if userID == "" {
		return 0
	}
	p, err := s.resolvePrincipal(ctx, principal.Request{
		UserID: userID, ProjectID: proj.ID, WorkspaceID: proj.WorkspaceID,
		Role: wsRole, ScopesRead: true,
	})
	if err != nil {
		if !errors.Is(err, principal.ErrNoMember) {
			slog.WarnContext(ctx, "source summons: cannot resolve the member's permissions; the member is not told",
				"project", proj.ID, "user_id", userID, "error", err)
		}
		return 0
	}
	return p.Project
}

// notifySourceOwners persists and pushes one notification per eligible source
// owner for a freshly opened source-review task. It is the fan-out half of the
// summons: the task carries a single assignee, the notification carries the
// whole reach.
func (s *Server) notifySourceOwners(ctx context.Context, task *bstore.Task, owners []string, title, body string) {
	if s.NotificationDispatcher == nil || task == nil {
		return
	}
	if len(owners) == 0 {
		// Not an error: a project whose members hold no source-editing right
		// still gets the task in the queue, where an admin can pick it up. Worth
		// a line, because it is also what a mis-configured role set looks like.
		slog.InfoContext(ctx, "source review opened with no eligible source owner; the task is unassigned",
			"project", task.ProjectID, "task", task.ID)
		return
	}
	s.NotificationDispatcher.DispatchToUsers(ctx, owners, bstore.Notification{
		Type:      bstore.NotificationTaskAssigned,
		Title:     title,
		Body:      body,
		ProjectID: task.ProjectID,
		LinkURL:   event.TaskLink(s.workspaceSlugOf(ctx, task.WorkspaceID), task),
		Category:  string(bstore.CategoryTask),
		TaskID:    task.ID,
		ActorID:   task.CreatedBy,
		Priority:  string(task.Priority),
	})
}

// priorApprovers names the people whose approvals a source change is about to
// undo. A source edit demotes every established target on the block
// (the decision.stale demotion in the store): that is somebody's finished work
// being reopened, and they learn about it from this summons or not at all.
//
// The decision ledger is the record of who decided what, so the reviewers are
// read from it rather than inferred from the block. DecidedBy is written as the
// decider's email when the auth store could resolve one and the opaque user id
// otherwise (recordReviewDecision), so both spellings resolve back to a user
// here; machine deciders ("ai/…", "agent/…", "tool/…") are nobody to notify.
//
// Best-effort throughout: a store without the ledger capability, an unreadable
// block, or an unresolvable name yields fewer recipients, never an error.
func (s *Server) priorApprovers(ctx context.Context, projectID, stream, blockID string) []string {
	ds, ok := s.ContentStore.(platstore.DecisionStore)
	if !ok || projectID == "" || blockID == "" {
		return nil
	}
	sb, err := s.ContentStore.GetBlock(ctx, projectID, stream, blockID)
	if err != nil || sb == nil || sb.SourceID == "" {
		return nil
	}
	decisions, err := ds.ListUnitDecisions(ctx, projectID, stream)
	if err != nil {
		slog.WarnContext(ctx, "source summons: cannot read the decision ledger; the demoted approval's reviewer will not be told",
			"project", projectID, "block", blockID, "error", err)
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, d := range decisions {
		if d.Unit != sb.SourceID {
			continue
		}
		if d.ReviewState != "approved" {
			continue
		}
		userID := s.userIDForDecider(ctx, d.DecidedBy)
		if userID == "" || seen[userID] {
			continue
		}
		seen[userID] = true
		out = append(out, userID)
	}
	return out
}

// userIDForDecider maps a decision ledger's DecidedBy back to a user id.
// Returns "" for a machine decider or a name no user answers to.
func (s *Server) userIDForDecider(ctx context.Context, decidedBy string) string {
	if decidedBy == "" || s.AuthStore == nil {
		return ""
	}
	if strings.HasPrefix(decidedBy, "ai/") || platauth.IsMachineIdentity(decidedBy) {
		return ""
	}
	if strings.Contains(decidedBy, "@") {
		if u, err := s.AuthStore.GetUserByEmail(ctx, decidedBy); err == nil && u != nil {
			return u.ID
		}
		return ""
	}
	if u, err := s.AuthStore.GetUser(ctx, decidedBy); err == nil && u != nil {
		return u.ID
	}
	return ""
}

// notifyDemotedApprovers tells the reviewers whose approvals a proposed source
// change would undo, minus anyone already summoned as a source owner (they have
// the fuller message). The wording addresses them as approvers: it tells them
// their decision is at stake and asks for no decision, so the link opens the
// text and not the review queue.
//
// The link names the document and the text, so an approver who may no longer open
// the project's content is not told.
func (s *Server) notifyDemotedApprovers(ctx context.Context, proj *platstore.Project, task *bstore.Task, p *bstore.ProposedSourceChange, owners, approvers []string) {
	if s.NotificationDispatcher == nil || task == nil || len(approvers) == 0 {
		return
	}
	summoned := make(map[string]bool, len(owners))
	for _, o := range owners {
		summoned[o] = true
	}
	var tell []string
	for _, a := range approvers {
		if !summoned[a] && s.mayOpenContent(ctx, proj, a) {
			tell = append(tell, a)
		}
	}
	if len(tell) == 0 {
		return
	}
	s.NotificationDispatcher.DispatchToUsers(ctx, tell, bstore.Notification{
		Type:      bstore.NotificationTaskAssigned,
		Title:     "A proposed source change affects your approval",
		Body:      "If the proposed source change is approved, the translations you approved for this content are re-drafted.",
		ProjectID: task.ProjectID,
		LinkURL: applink.Passage(s.workspaceSlugOf(ctx, task.WorkspaceID), p.ProjectID, p.Stream,
			passage.At(p.ItemName, p.BlockID, model.EditionKey{})),
		Category: string(bstore.CategoryTask),
		TaskID:   task.ID,
		ActorID:  task.CreatedBy,
		Priority: string(task.Priority),
	})
}
