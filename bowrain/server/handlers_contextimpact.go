package server

import (
	"net/http"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/contextnav"
)

// HandleContextImpact answers GET /:ws/:id/context/impact (C-05, "Impact:
// freshness before a change"): kind=term_rule with term, replacement, scope
// and locale, or kind=move (collection, to) or kind=voice (profile, voice).
// It asks core/contextnav.Impact, the function `kapi context impact` asks,
// over the server's sources and platgraph.ImpactGovernance. The server holds
// no recipe, so a move or a voice change is answered as not evaluable. The
// route reads; nothing is written.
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
	ctx := c.Request().Context()
	src, err := s.navSources(c)
	if err != nil {
		return serverErr(c, err)
	}
	projectID := c.Param("id")
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return serverErr(c, err)
	}
	slug := ""
	if proj != nil && s.AuthStore != nil && proj.WorkspaceID != "" {
		if ws, werr := s.AuthStore.GetWorkspace(ctx, proj.WorkspaceID); werr == nil && ws != nil {
			slug = ws.Slug
		}
	}
	voiceCtx := s.editorVoiceContext()
	binding := jobs.TranslateBinding{
		Store: s.ContentStore, Voice: voiceCtx.Voice, WorkspaceDefault: voiceCtx.WorkspaceDefault,
		Terms: editorTerms(ctx, voiceCtx, slug, projectID), Project: proj,
		ProjectID: projectID, Stream: src.Scope.Stream,
	}
	if proj != nil {
		binding.WorkspaceID = proj.WorkspaceID
	}
	src.Governance = platgraph.ImpactGovernance{Content: s.ContentStore, Binding: binding}
	ans, err := contextnav.Impact(ctx, src, change)
	if err != nil {
		return navError(c, err)
	}
	return c.JSON(http.StatusOK, ans)
}
