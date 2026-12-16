package server

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/primpact"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A draft label from someone who may not turn drafting on is refused, and
// the pull request check says so without naming who may: on a public
// repository anyone reads it. The people who may, the project's managers,
// are told inside Bowrain instead, through forge.draft_label.refused.

// publishDraftLabelRefused publishes forge.draft_label.refused for a label
// the overlay st of proj has just refused. handleDraftLabel calls it only
// when the refusal changed the overlay, so a redelivered webhook, or a
// second event for a label still in place, publishes nothing.
func (s *Server) publishDraftLabelRefused(ctx context.Context, proj *platstore.Project, st *platstore.Stream, ev forge.PullRequestEvent) {
	if s.EventBus == nil || proj == nil || st == nil {
		return
	}
	s.EventBus.Publish(platev.Event{
		Type:        platev.EventDraftLabelRefused,
		Source:      "forge",
		ProjectID:   proj.ID,
		WorkspaceID: proj.WorkspaceID,
		Timestamp:   time.Now().UTC(),
		Data: map[string]string{
			"repo":           ev.RepoPath,
			"pr":             strconv.Itoa(ev.Number),
			"pr_url":         ev.HTMLURL,
			"sender":         ev.Sender,
			"stream":         st.Name,
			"workspace_slug": s.workspaceSlugOf(ctx, proj.WorkspaceID),
		},
	})
}

// subscribeDraftLabelRefusals tells a project's managers about each refused
// draft label. It is separate from the dispatcher's generic event map, which
// tells every member of the project: only a manager can act on this one.
func (s *Server) subscribeDraftLabelRefusals() {
	if s.EventBus == nil {
		return
	}
	s.EventBus.SubscribeGroup("draft-label-refusals", func(ev platev.Event) error {
		if ev.Type != platev.EventDraftLabelRefused {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		s.notifyDraftLabelRefused(ctx, ev)
		return nil
	})
}

// notifyDraftLabelRefused sends one notification per manager of the event's
// project who keeps project notifications on in the web. The notification
// is keyed on the event, so a redelivered event reaches nobody twice.
func (s *Server) notifyDraftLabelRefused(ctx context.Context, ev platev.Event) {
	if s.NotificationDispatcher == nil || s.ContentStore == nil || ev.ProjectID == "" {
		return
	}
	proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
	if err != nil || proj == nil {
		slog.WarnContext(ctx, "draft label refused: reading the project failed; nobody is told",
			"project", ev.ProjectID, "error", err)
		return
	}
	slug := ev.Data["workspace_slug"]
	var to []string
	for _, id := range s.projectManagers(ctx, proj) {
		if s.PreferenceStore != nil && slug != "" {
			pref, err := s.PreferenceStore.Get(ctx, id, slug, bstore.CategoryProject)
			if err == nil && pref != nil && !pref.Web {
				continue
			}
		}
		to = append(to, id)
	}
	if len(to) == 0 {
		slog.InfoContext(ctx, "draft label refused: the project has no manager to tell", "project", proj.ID)
		return
	}
	title, body := draftLabelRefusedText(ev.Data)
	s.NotificationDispatcher.DispatchToUsers(ctx, to, bstore.Notification{
		Type:          bstore.NotificationDraftLabelRefused,
		Title:         title,
		Body:          body,
		ProjectID:     proj.ID,
		LinkURL:       ev.Data["pr_url"],
		Category:      string(bstore.CategoryProject),
		ActorName:     "@" + ev.Data["sender"],
		Priority:      "normal",
		SourceEventID: ev.ID,
	})
}

// draftLabelRefusedText is the title and body of the notification: the pull
// request, who added the label, and how a manager turns drafting on.
func draftLabelRefusedText(data map[string]string) (title, body string) {
	pr := data["repo"] + "#" + data["pr"]
	title = "Drafting requested on " + pr
	body = fmt.Sprintf("@%s added the %s label to %s. Drafting stays off: the label turns it on only when a project manager "+
		"with a linked GitHub account adds it. To draft the preview, link your GitHub account under Account settings, "+
		"then remove the label and add it again.", data["sender"], primpact.DraftLabel, pr)
	return title, body
}

// projectManagers returns the members who hold the manage-project
// permission in the project. The read is bounded by the workspace's
// membership.
func (s *Server) projectManagers(ctx context.Context, proj *platstore.Project) []string {
	if s.AuthStore == nil || proj.WorkspaceID == "" {
		return nil
	}
	members, err := s.AuthStore.ListMembers(ctx, proj.WorkspaceID)
	if err != nil {
		slog.WarnContext(ctx, "draft label refused: listing the workspace's members failed",
			"workspace_id", proj.WorkspaceID, "error", err)
		return nil
	}
	var out []string
	for _, m := range members {
		if m == nil || m.UserID == "" {
			continue
		}
		p, err := s.principals().Resolve(ctx, principal.Request{UserID: m.UserID, ProjectID: proj.ID, WorkspaceID: proj.WorkspaceID})
		if err != nil || !p.Project.Has(platauth.PermManageProject) {
			continue
		}
		out = append(out, m.UserID)
	}
	return out
}
