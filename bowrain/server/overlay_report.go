package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/applink"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/primpact"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/venue"
)

// An overlay's state is shown where it came from (#4487, stage 3). Each
// time its ship states are derived (after a preview lands and after the
// convergence run that recycles it), the server builds one OverlayReport
// and hands it to the adapter for the overlay's origin. A GitHub pull
// request gets a check run on its latest head. A named preview is shown on
// its page only, and an origin with no adapter gets nothing more.

// overlayRow returns a project's stream when it is an overlay, or nil. An error
// says that the stream could not be read, so neither is known.
func (s *Server) overlayRow(ctx context.Context, projectID, stream string) (*platstore.Stream, error) {
	if s.ContentStore == nil || stream == mainStream {
		return nil, nil
	}
	st, err := s.ContentStore.GetStream(ctx, projectID, stream)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read stream %s: %w", stream, err)
	}
	if st == nil || !st.IsOverlay() {
		return nil, nil
	}
	return st, nil
}

// overlayReport projects an overlay's derived stats into the report its
// origin shows.
func (s *Server) overlayReport(ctx context.Context, proj *platstore.Project, st *platstore.Stream, stats *platstore.TranslationDashboardStats) primpact.OverlayReport {
	rep := primpact.OverlayReport{ProjectName: proj.Name}
	switch {
	case st.Drafts():
		rep.DraftingBy = drafterForForge(st)
	case st.DraftingRefusedBy() != "":
		rep.DraftingRefusedBy = st.DraftingRefusedBy()
	case st.DraftingSuspended() != "":
		rep.DraftingSuspended = st.DraftingSuspended()
	case st.DraftingBy() != "":
		rep.DraftingSuspended = "the preview holds content from a head other than the one drafting was turned on at"
	}
	if slug := s.workspaceSlugOf(ctx, proj.WorkspaceID); slug != "" {
		rep.OverlayURL = s.absoluteAppURL(applink.Project(slug, proj.ID, st.Name))
	}
	for _, ls := range stats.LocaleStats {
		rep.Languages = append(rep.Languages, primpact.OverlayLanguage{
			Locale: ls.Locale, Translated: ls.TranslatedBlocks, Total: ls.TotalBlocks, FailingChecks: ls.FailingChecks,
		})
	}
	return rep
}

// reportOverlay shows an overlay's state on its origin.
func (s *Server) reportOverlay(ctx context.Context, proj *platstore.Project, st *platstore.Stream, stats *platstore.TranslationDashboardStats) {
	if proj == nil || st == nil || stats == nil {
		return
	}
	if st.Origin().Kind == venue.OriginGitHubPullRequest {
		s.reportOverlayOnGitHub(ctx, proj, st, s.overlayReport(ctx, proj, st, stats))
	}
}

// reportOverlayOnGitHub posts an overlay's report as a check run on its pull
// request's latest head. The origin is the client's claim, so the pull
// request's repository must be bound to the overlay's project by a forge
// connector in the project's workspace, and the App installation must belong
// to that workspace: an overlay never writes to a repository its project is
// not bound to. A report identical to the last one posted for the same head
// is not posted again.
func (s *Server) reportOverlayOnGitHub(ctx context.Context, proj *platstore.Project, st *platstore.Stream, rep primpact.OverlayReport) {
	repo, number, ok := st.Origin().GitHubPullRequest()
	if !ok || s.GitHubApp == nil || s.PRImpactHeads == nil || s.ConnectorConfigStore == nil {
		return
	}
	log := slog.With("project", proj.ID, "stream", st.Name, "repo", repo, "pr", number)
	cfg, ok := s.forgeConfigByRepo(ctx, repo)
	if !ok || cfg.Config["project_id"] != proj.ID || cfg.WorkspaceID != proj.WorkspaceID {
		log.InfoContext(ctx, "overlay report: the pull request's repository is not bound to the overlay's project, so nothing is posted")
		return
	}
	head, err := s.PRImpactHeads.Latest(ctx, repo, number)
	if err != nil || head == "" {
		log.InfoContext(ctx, "overlay report: no head is recorded for the pull request yet, so nothing is posted", "error", err)
		return
	}
	inst, err := s.GitHubApp.InstallationForRepo(ctx, repo)
	if err != nil {
		log.WarnContext(ctx, "overlay report: resolving the App installation failed", "error", err)
		return
	}
	if s.ForgeInstallationStore != nil {
		owned, err := s.ForgeInstallationStore.OwnedBy(ctx, inst, proj.WorkspaceID)
		if err != nil || !owned {
			log.WarnContext(ctx, "overlay report: the App installation does not belong to the project's workspace, so nothing is posted", "installation", inst)
			return
		}
	}

	out := rep.CheckOutput()
	key := [3]string{proj.ID, st.Name, head}
	sent := [3]string{rep.Conclusion(), out.Title, out.Summary}
	if last, ok := s.overlayReported.Load(key); ok && last == sent {
		return
	}
	_, err = s.GitHubApp.CreateCheckRun(ctx, inst, repo, forge.CheckRun{
		Name:        primpact.OverlayCheckName,
		HeadSHA:     head,
		Status:      "completed",
		Conclusion:  rep.Conclusion(),
		CompletedAt: time.Now().UTC().Format(time.RFC3339),
		DetailsURL:  rep.OverlayURL,
		ExternalID:  "overlay:" + strconv.Itoa(number),
		Output:      &out,
	})
	if err != nil {
		log.WarnContext(ctx, "overlay report: posting the check failed", "error", err)
		return
	}
	s.overlayReported.Store(key, sent)
	log.InfoContext(ctx, "overlay report: posted", "conclusion", rep.Conclusion(), "head", head)
}

// closeOverlaysOf deletes the overlays of an origin that has closed, such as
// a merged or closed pull request, in the project a forge connector binds.
//
// With promote, the overlays first carry their review onto main
// (promoteOverlayDecisions): the caller sets it only for a merge into the
// tracked branch.
func (s *Server) closeOverlaysOf(ctx context.Context, cfg bstore.ConnectorConfig, origin venue.OverlayOrigin, promote bool) {
	s.forOverlaysOf(ctx, cfg, origin, func(proj *platstore.Project, st *platstore.Stream) {
		if promote {
			s.promoteOverlaysOf(ctx, proj, st)
		}
		s.closeOverlay(ctx, proj.ID, st.Name, origin.String())
	})
}

// closeOverlay deletes an overlay with its content, and forgets the reports
// posted for it.
func (s *Server) closeOverlay(ctx context.Context, projectID, stream, why string) {
	if err := s.ContentStore.DeleteStream(ctx, projectID, stream); err != nil {
		slog.WarnContext(ctx, "overlay close: deleting the overlay failed; the idle sweep removes it later",
			"project", projectID, "stream", stream, "origin", why, "error", err)
		return
	}
	s.dropDashboards(func(k dashboardKey, _ *dashboardCacheEntry) bool {
		return k.project == projectID && k.stream == stream
	})
	s.overlayReported.Range(func(k, _ any) bool {
		if key, ok := k.([3]string); ok && key[0] == projectID && key[1] == stream {
			s.overlayReported.Delete(k)
		}
		return true
	})
	slog.InfoContext(ctx, "overlay close: deleted the overlay of a closed origin", "project", projectID, "stream", stream, "origin", why)
}
