package server

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/contextnav"
)

// The navigation questions over a project's context graph (C-06), on the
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
	g.GET("/:id/context/impact", s.HandleContextImpact)
	g.GET("/:id/context/explain", s.HandleContextExplain)
	g.GET("/:id/context/decision", s.HandleContextDecision)
}

// navSources opens the navigation sources for the request's project.
func (s *Server) navSources(c *echo.Context) (contextnav.Sources, error) {
	wsID, _ := c.Get("workspace_id").(string)
	var g contextgraph.EdgeReader
	if s.GraphStore != nil {
		g = s.GraphStore
	}
	return platgraph.NavSources(c.Request().Context(), s.ContentStore, g, wsID, c.Param("id"), c.QueryParam("stream"))
}

// navError answers a navigation failure: a node that does not exist is a 404,
// like any other id the caller cannot see.
func navError(c *echo.Context, err error) error {
	if errors.Is(err, contextnav.ErrNotFound) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: err.Error()})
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

// HandleContextMap answers GET /:ws/:id/context/map, or one point laid out by
// document or kind with ?zoom=true&point=profile/channel&by=.
func (s *Server) HandleContextMap(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	src, err := s.navSources(c)
	if err != nil {
		return serverErr(c, err)
	}
	zoom, _ := strconv.ParseBool(c.QueryParam("zoom"))
	ans, err := contextnav.MapSummaryOf(c.Request().Context(), src, contextnav.MapRequest{
		Point: c.QueryParam("point"), Zoom: zoom, By: contextnav.MapBy(c.QueryParam("by")),
	})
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
// the id written document|unit|variant. The server answers with the decision
// and the fingerprint it recorded; it keeps no operation log to reconstruct the
// context from, and the answer says so.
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
