package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/primpact"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/venue"
)

// Drafting in an overlay is opt-in (#4487, stage 5). Until a member turns it
// on, content memory recycles what it holds and nothing is drafted with AI.
// Turned on, the overlay drafts like any stream: through the normal
// translation jobs, so the workspace's credits, AI quota and rate limits
// govern it as they govern main. The overlay records who turned it on.
//
// A member turns it on through the stream API. A forge maps its own signal
// onto the same switch: on GitHub, the primpact.DraftLabel label on the pull
// request, which only a person GitHub lets label the pull request (triage
// access) can add. Removing the label turns drafting off.
//
// Turning drafting on approves the content of one head. A fork's pull
// request drafts only while its overlay holds that head's content
// (platstore.Stream.Drafts), so a fork's later push drafts nothing until
// someone labels the new head.

// setOverlayDrafting turns drafting on, as by, for the content of head, or
// off when by is "", and also sets the overlay properties in extra. Turned
// on, it releases the work the overlay's view held for drafting and starts
// the stream's run. It changes the drafting properties alone, so no other
// write to the stream can undo it, and reports whether anything changed.
func (s *Server) setOverlayDrafting(ctx context.Context, projectID, stream, by, head string, extra map[string]string) (bool, error) {
	st, err := s.ContentStore.GetStream(ctx, projectID, stream)
	if err != nil {
		return false, err
	}
	if !st.IsOverlay() {
		return false, fmt.Errorf("stream %q is not an overlay", stream)
	}
	same := st.DraftingBy() == by && st.DraftingHead() == head && st.DraftingSuspended() == ""
	for k, v := range extra {
		same = same && st.Properties[k] == v
	}
	if same {
		return false, nil
	}
	overlays, ok := platstore.Overlays(s.ContentStore)
	if !ok {
		return false, errors.New("this server keeps no overlay streams")
	}
	set, unset := platstore.DraftingChange(by, head, time.Now())
	if set == nil {
		set = map[string]string{}
	}
	maps.Copy(set, extra)
	if err := overlays.SetStreamProperties(ctx, projectID, stream, set, unset); err != nil {
		return false, err
	}
	slog.InfoContext(ctx, "overlay drafting changed", "project", projectID, "stream", stream, "drafting_by", by, "head", head)
	if by != "" {
		s.resumeDrafting(ctx, projectID, stream)
	}
	return true, nil
}

// resumeDrafting releases the work an overlay's view held while it drafted
// nothing, or starts the stream's run when nothing was held.
func (s *Server) resumeDrafting(ctx context.Context, projectID, stream string) {
	if s.convergence == nil {
		return
	}
	if s.ConvergenceRunStore != nil && s.convergence.releaseStream(ctx, projectID, stream, StallDraftingOff) {
		return
	}
	if _, _, err := s.convergence.StartRun(context.WithoutCancel(ctx), projectID, stream, "drafting", nil); err != nil {
		slog.WarnContext(ctx, "overlay drafting: starting the run failed; the next preview starts one",
			"project", projectID, "stream", stream, "error", err)
	}
}

// HandleSetOverlayDrafting turns drafting in an overlay on or off.
// PUT /:id/streams/:stream/drafting {"on": true|false}
func (s *Server) HandleSetOverlayDrafting(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageStreams); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}
	var req struct {
		On bool `json:"on"`
	}
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	actor := requestActorOf(c)
	if actor.isTool() || actor.UserID == "" {
		return apiErr(c, http.StatusForbidden, "a member turns drafting on or off, not a tool")
	}
	projectID, stream := c.Param("id"), unescapeParam(c.Param("stream"))
	st, err := s.ContentStore.GetStream(c.Request().Context(), projectID, stream)
	if err != nil || st == nil {
		return apiErr(c, http.StatusNotFound, fmt.Sprintf("stream %q not found", stream))
	}
	if !st.IsOverlay() {
		return apiErr(c, http.StatusConflict, fmt.Sprintf("stream %q is not an overlay: drafting is opt-in in an overlay only", stream))
	}
	// A member approves the content the overlay holds now.
	by, head := "", ""
	if req.On {
		by, head = memberDrafterPrefix+actor.UserID, st.ContentHead()
	}
	if _, err := s.setOverlayDrafting(c.Request().Context(), projectID, stream, by, head, nil); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{
		"stream": stream, "drafting": req.On, "drafting_by": by,
		"drafting_by_name": s.drafterForMembers(c.Request().Context(), by),
	})
}

// memberDrafterPrefix marks a drafter who is a workspace member, by user id.
// The id, never an email, is stored, because a forge may show the overlay's
// state on a public pull request.
const memberDrafterPrefix = "member:"

// drafterForMembers names who turned drafting on for the workspace's own
// members: a member by their display name, a forge account by its login.
func (s *Server) drafterForMembers(ctx context.Context, by string) string {
	if id, ok := strings.CutPrefix(by, memberDrafterPrefix); ok {
		return s.displayName(ctx, id)
	}
	return by
}

// drafterForForge names who turned drafting on where anyone may read it,
// such as a check run on a public pull request: a member as "a workspace
// member", and a forge account by its login, which the forge shows anyway.
func drafterForForge(by string) string {
	if strings.HasPrefix(by, memberDrafterPrefix) {
		return "a workspace member"
	}
	return by
}

// handleDraftLabel maps the primpact.DraftLabel label on a pull request
// onto its overlay's drafting: added turns it on, as the person who added
// it, for the content of the head it was added at, and removed turns it off.
// A label added at a head other than the latest one recorded for the pull
// request turns nothing on, since the person approved content that is no
// longer the pull request's. Any other label is acknowledged and ignored.
func (s *Server) handleDraftLabel(c *echo.Context, cfg bstore.ConnectorConfig, ev forge.PullRequestEvent) error {
	ctx := c.Request().Context()
	if !strings.EqualFold(ev.Label, primpact.DraftLabel) || !s.ownsInstallation(ctx, cfg, ev) {
		return c.NoContent(http.StatusAccepted)
	}
	by, head := "", ""
	if ev.Action == "labeled" {
		if ev.Sender == "" || ev.HeadSHA == "" {
			return c.NoContent(http.StatusAccepted)
		}
		if s.PRImpactHeads != nil {
			latest, err := s.PRImpactHeads.Latest(ctx, ev.RepoPath, ev.Number)
			if err != nil || (latest != "" && latest != ev.HeadSHA) {
				slog.InfoContext(ctx, "overlay drafting: the label names a head other than the pull request's latest; drafting stays as it was",
					"repo", ev.RepoPath, "pr", ev.Number, "label_head", ev.HeadSHA, "latest_head", latest, "error", err)
				return c.NoContent(http.StatusAccepted)
			}
		}
		by, head = "github:"+ev.Sender, ev.HeadSHA
	}
	extra := map[string]string{platstore.StreamPropertySameRepository: strconv.FormatBool(!ev.Fork())}
	s.forOverlaysOf(ctx, cfg, pullRequestOrigin(ev), func(proj *platstore.Project, st *platstore.Stream) {
		if _, err := s.setOverlayDrafting(ctx, proj.ID, st.Name, by, head, extra); err != nil {
			slog.WarnContext(ctx, "overlay drafting: changing the setting failed",
				"project", proj.ID, "stream", st.Name, "error", err)
		}
	})
	return c.NoContent(http.StatusAccepted)
}

// ownsInstallation reports whether a pull request event comes through a
// GitHub App installation that belongs to the forge connector's workspace.
func (s *Server) ownsInstallation(ctx context.Context, cfg bstore.ConnectorConfig, ev forge.PullRequestEvent) bool {
	if ev.InstallationID == 0 || s.ForgeInstallationStore == nil {
		return false
	}
	owned, err := s.ForgeInstallationStore.OwnedBy(ctx, ev.InstallationID, cfg.WorkspaceID)
	if err != nil || !owned {
		slog.InfoContext(ctx, "overlay: the installation does not belong to the connector's workspace",
			"repo", ev.RepoPath, "installation", ev.InstallationID, "error", err)
		return false
	}
	return true
}

// forOverlaysOf calls fn for each overlay of an origin in the project a
// forge connector binds. An origin's reference is matched without regard to
// case, as GitHub matches repository names.
func (s *Server) forOverlaysOf(ctx context.Context, cfg bstore.ConnectorConfig, origin venue.OverlayOrigin, fn func(*platstore.Project, *platstore.Stream)) {
	proj, ok := s.prImpactProject(ctx, cfg)
	if !ok {
		return
	}
	streams, err := s.ContentStore.ListStreams(ctx, proj.ID, true)
	if err != nil {
		slog.WarnContext(ctx, "overlay: listing the project's streams failed", "project", proj.ID, "error", err)
		return
	}
	for _, st := range streams {
		o := st.Origin()
		if st.IsOverlay() && o.Kind == origin.Kind && strings.EqualFold(o.Ref, origin.Ref) {
			fn(proj, st)
		}
	}
}

// pullRequestOrigin is the overlay origin of a GitHub pull request event.
func pullRequestOrigin(ev forge.PullRequestEvent) venue.OverlayOrigin {
	return venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: fmt.Sprintf("%s#%d", ev.RepoPath, ev.Number)}
}

// trackPullRequestHead records a pull request's latest head and what its
// overlays need to know of it, for any event but a close or a label,
// whatever branch the pull request targets. It marks each overlay of a pull
// request from the base repository as such, whose drafting then holds
// across pushes. On a fork's new head it records why drafting stopped, for
// the check to show; what stops drafting is the overlay's content no longer
// being the approved head's (platstore.Stream.Drafts), so a failure here
// drafts nothing either way.
func (s *Server) trackPullRequestHead(ctx context.Context, cfg bstore.ConnectorConfig, ev forge.PullRequestEvent) {
	if !s.ownsInstallation(ctx, cfg, ev) {
		return
	}
	if s.PRImpactHeads != nil && ev.HeadSHA != "" {
		if err := s.PRImpactHeads.Note(ctx, ev.RepoPath, ev.Number, ev.HeadSHA); err != nil {
			slog.WarnContext(ctx, "pull request: recording the head failed",
				"repo", ev.RepoPath, "pr", ev.Number, "error", err)
		}
	}
	overlays, ok := platstore.Overlays(s.ContentStore)
	if !ok {
		return
	}
	s.forOverlaysOf(ctx, cfg, pullRequestOrigin(ev), func(proj *platstore.Project, st *platstore.Stream) {
		set := map[string]string{}
		if same := strconv.FormatBool(!ev.Fork()); st.Properties[platstore.StreamPropertySameRepository] != same {
			set[platstore.StreamPropertySameRepository] = same
		}
		if ev.Fork() && st.DraftingBy() != "" && st.DraftingHead() != ev.HeadSHA && st.DraftingSuspended() == "" {
			set[platstore.StreamPropertyDraftingSuspended] = fmt.Sprintf("the fork pushed %s after drafting was turned on", shortHead(ev.HeadSHA))
		}
		if len(set) == 0 {
			return
		}
		if err := overlays.SetStreamProperties(ctx, proj.ID, st.Name, set, nil); err != nil {
			slog.WarnContext(ctx, "overlay: recording the pull request's head failed; a fork's overlay drafts nothing regardless",
				"project", proj.ID, "stream", st.Name, "error", err)
			return
		}
		if set[platstore.StreamPropertySameRepository] == "true" && st.DraftingBy() != "" {
			s.resumeDrafting(ctx, proj.ID, st.Name)
		}
	})
}

// shortHead is the first seven characters of a commit id.
func shortHead(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
