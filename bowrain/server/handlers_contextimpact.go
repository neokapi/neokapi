package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/contextnav"
)

// HandleContextImpact answers GET /:ws/:id/context/impact (the freshness and the composite ref AD, "Impact:
// freshness before a change"): kind=term_rule with term, replacement, scope
// and locale, or kind=move (collection, to) or kind=voice (profile, voice).
// It asks core/contextnav.Impact, the function `kapi context impact` asks,
// over the server's sources. A project whose stream holds a governance
// document and whose context holds an operation log is resolved as a checkout
// resolves it (platgraph.ProjectContext.Impact), every kind of change
// included. Otherwise a term rule is resolved over the server's own stores
// (platgraph.ImpactGovernance), and a move or a voice change is answered as
// not evaluable. The route reads; nothing is written.
func (s *Server) HandleContextImpact(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	change := contextnav.Change{
		Kind:       contextnav.ChangeKind(c.QueryParam("kind")),
		Collection: c.QueryParam("collection"), To: c.QueryParam("to"),
		Profile: c.QueryParam("profile"), Voice: c.QueryParam("voice"),
		Term: c.QueryParam("term"), Replacement: c.QueryParam("replacement"),
		Scope: c.QueryParam("scope"), Locale: c.QueryParam("locale"),
	}
	if err := change.Validate(); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	src, err := s.impactSources(c)
	if err != nil {
		return serverErr(c, err)
	}
	if src.Drafting, err = s.impactDrafting(c.Request().Context(), c.Param("id"), src.Scope.Stream); err != nil {
		return serverErr(c, err)
	}
	ans, err := contextnav.Impact(c.Request().Context(), src, change)
	if err != nil {
		return navError(c, err)
	}
	return c.JSON(http.StatusOK, ans)
}

// impactDrafting counts the tokens of the requests a run drafts the project's
// texts with.
func (s *Server) impactDrafting(ctx context.Context, projectID, stream string) (func(context.Context, string, string) (contextnav.DraftCounter, error), error) {
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return platgraph.Drafting(s.ContentStore, s.draftBinding(proj, stream)), nil
}

// draftBinding is the binding that counts the requests of a run
// (jobs.TranslateBinding.CountRequests). It has no terms, which the count does
// not read.
func (s *Server) draftBinding(proj *platstore.Project, stream string) jobs.TranslateBinding {
	voiceCtx := s.editorVoiceContext()
	return jobs.TranslateBinding{
		Store: s.ContentStore, Voice: voiceCtx.Voice, WorkspaceDefault: voiceCtx.WorkspaceDefault,
		Project: proj, WorkspaceID: proj.WorkspaceID, ProjectID: proj.ID, Stream: stream,
	}
}

// impactSources is the navigation sources with the governance resolver impact
// asks: the project's governing context when the server holds a governance
// document and an operation log, the server's own stores for a term rule
// otherwise.
func (s *Server) impactSources(c *echo.Context) (contextnav.Sources, error) {
	ctx := c.Request().Context()
	src, err := s.navSources(c)
	if err != nil {
		return src, err
	}
	projectID := c.Param("id")
	pc, err := s.navProjectContext(ctx, projectID, src.Scope.Stream)
	if err != nil {
		return src, err
	}
	if pc.Ready() {
		src.Governance = pc.Impact(time.Now().UTC())
		return src, nil
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return src, err
	}
	voiceCtx := s.editorVoiceContext()
	binding := jobs.TranslateBinding{
		Store: s.ContentStore, Voice: voiceCtx.Voice, WorkspaceDefault: voiceCtx.WorkspaceDefault,
		Project: proj, ProjectID: projectID, Stream: src.Scope.Stream,
	}
	if proj != nil {
		binding.WorkspaceID = proj.WorkspaceID
		tb, err := s.projectTermsByID(ctx, proj.WorkspaceID, projectID)
		switch {
		case errors.Is(err, errKnowledgeUnavailable), errors.Is(err, errNoPgDB):
			// The server keeps no terms.
		case err != nil:
			return src, binding.TermsUnread(ctx, err)
		case tb != nil:
			binding.Terms = tb
		}
	}
	src.Governance = platgraph.ImpactGovernance{Content: s.ContentStore, Binding: binding}
	return src, nil
}
