package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/memory"
)

// The navigation questions over a project's context graph (the context retrieval AD), on the
// server. Each route asks the function `kapi context <verb>` and its MCP tool
// ask locally (core/contextnav), over the sources the server holds
// (platgraph.NavSources), so a body here is the document `--json` prints
// there. Every route reads; none writes.

// registerContextNavRoutes adds the navigation routes under the project group
// /:ws, which resolves and gates the project before a handler runs.
func (s *Server) registerContextNavRoutes(g *echo.Group) {
	g.GET("/:id/context/neighbours", s.HandleContextNeighbours)
	g.GET("/:id/context/similar", s.HandleContextSimilar)
	g.GET("/:id/context/map", s.HandleContextMap)
	g.GET("/:id/context/lens", s.HandleContextLens)
	g.GET("/:id/context/impact", s.HandleContextImpact)
	g.GET("/:id/context/explain", s.HandleContextExplain)
	g.GET("/:id/context/decision", s.HandleContextDecision)
	g.POST("/:id/context/redraft", s.HandleRedraft)
}

// navSources opens the navigation sources for the request's project. When the
// stream holds a governance document and the project's context holds an
// operation log, the decision context reconstructs from them.
func (s *Server) navSources(c *echo.Context) (contextnav.Sources, error) {
	return s.navSourcesOf(c, c.Param("id"))
}

// navSourcesOf is navSources for a project the route does not name.
func (s *Server) navSourcesOf(c *echo.Context, projectID string) (contextnav.Sources, error) {
	src, err := s.navReadSources(c, projectID)
	if err != nil {
		return src, err
	}
	ctx := c.Request().Context()
	pc, err := s.navProjectContext(ctx, projectID, src.Scope.Stream)
	if err != nil {
		return src, err
	}
	if pc.Ready() {
		src.History = pc.History()
	}
	return src, nil
}

// navReadSources is navSources without the decision context's history,
// which reads the project's operation log: the map reads none of it.
func (s *Server) navReadSources(c *echo.Context, projectID string) (contextnav.Sources, error) {
	wsID, _ := c.Get("workspace_id").(string)
	var g contextgraph.EdgeReader
	if s.GraphStore != nil {
		g = s.GraphStore
	}
	ctx := c.Request().Context()
	src, err := platgraph.NavSources(ctx, s.ContentStore, g, wsID, projectID, c.QueryParam("stream"))
	if err != nil {
		return src, err
	}
	if s.wsStores != nil {
		// The terms the graph's term uses are computed from, as the project
		// reads them.
		if tb, terr := s.wsStores.getProjectTerms(ctx, c.Param("ws"), projectID); terr == nil && tb != nil {
			src.Terms = tb
			src.Concepts = tb
		}
		if tm, merr := s.wsStores.getMemory(ctx, c.Param("ws")); merr == nil {
			if vr, ok := tm.(memory.VersionReader); ok {
				src.Versions = platgraph.ProjectVersions{Reader: vr, ProjectID: projectID}
			}
		}
	}
	return src, nil
}

// navProjectContext is what the server resolves a project's governing
// context from: the stream's governance document and the project's operation
// log. Either may be missing, and the answer then says what it cannot
// reconstruct (platgraph.ProjectContext.Ready).
func (s *Server) navProjectContext(ctx context.Context, projectID, stream string) (platgraph.ProjectContext, error) {
	var pc platgraph.ProjectContext
	governance, err := platstore.GovernanceProject(ctx, s.ContentStore, projectID, stream)
	if err != nil || governance == nil {
		return pc, err
	}
	pc.Project = governance
	pc.Source = governance.Defaults.SourceLanguage
	if pc.Source == "" {
		if proj, perr := s.ContentStore.GetProject(ctx, projectID); perr == nil && proj != nil {
			pc.Source = proj.DefaultSourceLanguage
		}
	}
	if _, ok := s.contextObjects(); !ok {
		return pc, nil
	}
	if pc.Log, pc.Key, err = s.ProjectLog(ctx, projectID); err != nil {
		return pc, err
	}
	// The ledger reads the log; nothing here records through it.
	if pc.Ledger, err = s.ContextSettler(projectID); err != nil {
		return pc, err
	}
	return pc, nil
}

// navError answers a navigation failure: a node that does not exist is a 404,
// like any other id the caller cannot see.
func navError(c *echo.Context, err error) error {
	if errors.Is(err, contextnav.ErrNotFound) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "not found"})
	}
	if _, ok := errors.AsType[*contextnav.RequestError](err); ok {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	return serverErr(c, err)
}

func queryInt(c *echo.Context, name string) int {
	n, _ := strconv.Atoi(c.QueryParam(name))
	return n
}

// HandleContextNeighbours answers GET /:ws/:id/context/neighbours?node=kind:id,
// with relation, limit and offset to page one shelf.
func (s *Server) HandleContextNeighbours(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	ref, err := contextnav.ParseRef(c.QueryParam("node"))
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	src, err := s.navSources(c)
	if err != nil {
		return serverErr(c, err)
	}
	if ref.Kind == contextnav.KindVoice {
		// A voice's page lists its rules from the workspace's voice store.
		s.attachLensSources(c, &src)
	}
	ans, err := contextnav.Neighbours(c.Request().Context(), src, contextnav.NeighboursRequest{
		Node: ref, Relation: c.QueryParam("relation"),
		Limit: queryInt(c, "limit"), Offset: queryInt(c, "offset"),
	})
	if err != nil {
		return navError(c, err)
	}
	return c.JSON(http.StatusOK, ans)
}

// HandleContextSimilar answers GET /:ws/:id/context/similar?block=<key>&mode=.
func (s *Server) HandleContextSimilar(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	mode, err := contextnav.ParseSimilarMode(c.QueryParam("mode"))
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	key := c.QueryParam("block")
	if ref, perr := contextnav.ParseRef(key); perr == nil {
		key = ref.ID
	}
	if key == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name a block with ?block=<content key>"})
	}
	src, err := s.navSources(c)
	if err != nil {
		return serverErr(c, err)
	}
	ans, err := contextnav.Similar(c.Request().Context(), src, contextnav.SimilarRequest{
		Block: key, Mode: mode, Limit: queryInt(c, "limit"),
	})
	if err != nil {
		return navError(c, err)
	}
	return c.JSON(http.StatusOK, ans)
}

// HandleContextMap answers GET /:ws/:id/context/map, one point laid out by
// document or kind with ?zoom=true&point=profile/channel&by=, or a slice of
// the project's files grouped by an axis with ?group_by=<axis> and any number
// of ?where=<axis>=<value> filters; ?where=<axis>= keeps the files on no value
// of the axis.
func (s *Server) HandleContextMap(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	zoom, _ := strconv.ParseBool(c.QueryParam("zoom"))
	req := contextnav.MapRequest{
		Point: c.QueryParam("point"), Zoom: zoom, By: contextnav.MapBy(c.QueryParam("by")),
		GroupBy: c.QueryParam("group_by"),
	}
	for _, w := range c.QueryParams()["where"] {
		f, ferr := contextnav.ParseAxisFilter(w)
		if ferr != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: ferr.Error()})
		}
		req.Where = append(req.Where, f)
	}
	src, err := s.navReadSources(c, c.Param("id"))
	if err != nil {
		return serverErr(c, err)
	}
	ans, err := contextnav.MapSummaryOf(c.Request().Context(), src, req)
	if err != nil {
		return navError(c, err)
	}
	return c.JSON(http.StatusOK, ans)
}

// HandleContextExplain answers GET /:ws/:id/context/explain?block=<key> or
// ?path=<file>, traced through the governance document the stream's last push
// carried. A stream that holds none answers with each collection's recorded
// point and reports the layers as unavailable.
func (s *Server) HandleContextExplain(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	req := contextnav.ExplainRequest{Block: c.QueryParam("block"), Path: c.QueryParam("path")}
	if ref, perr := contextnav.ParseRef(req.Block); perr == nil {
		req.Block = ref.ID
	}
	if req.Block == "" && req.Path == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name a block with ?block=<content key> or a file with ?path="})
	}
	src, err := s.navSources(c)
	if err != nil {
		return serverErr(c, err)
	}
	ans, err := contextnav.Explain(c.Request().Context(), src, req)
	if err != nil {
		return navError(c, err)
	}
	return c.JSON(http.StatusOK, ans)
}

// HandleContextDecision answers GET /:ws/:id/context/decision?decision=<id>,
// the id written document|unit|variant: the decision, the governing context
// reconstructed at its instant from the project's operation log over the
// stream's governance document, and what differs now. A project the server
// holds neither for answers with the decision and says it cannot reconstruct.
func (s *Server) HandleContextDecision(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	id := c.QueryParam("decision")
	if ref, perr := contextnav.ParseRef(id); perr == nil && ref.Kind == contextnav.KindDecision {
		id = ref.ID
	}
	if _, _, _, perr := contextnav.ParseDecisionRefID(id); perr != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: perr.Error()})
	}
	src, err := s.navSources(c)
	if err != nil {
		return serverErr(c, err)
	}
	ans, err := contextnav.DecisionContext(c.Request().Context(), src, contextnav.DecisionContextRequest{
		Decision: id, Limit: queryInt(c, "limit"),
	})
	if err != nil {
		return navError(c, err)
	}
	return c.JSON(http.StatusOK, ans)
}
