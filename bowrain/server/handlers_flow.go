package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/id"
)

// Flow definitions (Bowrain AD-013).
//
// Flows are server-side, project-scoped pipeline graphs (reader → tool(s) →
// writer). Automation `run_flow` actions reference a flow by id. Built-in
// flows (flowdef.BuiltInFlows) are always available and merged into the listing;
// project flows are persisted in the FlowDefStore and override or extend the
// built-in set. The merge is service.FlowCatalog, which the automation
// executor and the MCP run_flow tool resolve through as well.
//
// Flows are connector-agnostic: they apply to content from any connector
// (Kapi is one source among many). The flow graph never names a connector.

// HandleListFlowDefinitions returns built-in flows merged with the project's
// stored flow definitions, each stored one with its revision.
func (s *Server) HandleListFlowDefinitions(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	projectID := c.Param("id")

	defs, err := s.flowCatalog().Records(c.Request().Context(), projectID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, defs)
}

// HandleGetFlowDefinition returns a single flow definition (built-in or
// project-stored) by id.
func (s *Server) HandleGetFlowDefinition(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	projectID := c.Param("id")
	flowID := c.Param("flowId")

	def, err := s.flowCatalog().Record(c.Request().Context(), projectID, flowID)
	if errors.Is(err, service.ErrFlowNotFound) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "flow not found"})
	}
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, def)
}

// HandleCreateFlowDefinition creates a new project flow definition.
func (s *Server) HandleCreateFlowDefinition(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageAutomation); err != nil {
		return err
	}
	projectID := c.Param("id")
	if s.FlowDefStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "flow store not configured"})
	}

	var def flow.FlowDefinition
	if err := c.Bind(&def); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if def.ID == "" {
		def.ID = id.New()
	}
	if isBuiltInFlowID(def.ID) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "id collides with a built-in flow; choose another id"})
	}
	def.Source = "project"
	if err := def.Validate(); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.checkFlowLimits(&def); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.FlowDefStore.Create(c.Request().Context(), projectID, &def); err != nil {
		if errors.Is(err, bstore.ErrFlowDefExists) {
			return c.JSON(http.StatusConflict, ErrorResponse{Error: "a flow with this id exists; save it with a PUT to change it"})
		}
		return serverErr(c, err)
	}
	stored, err := s.FlowDefStore.Get(c.Request().Context(), projectID, def.ID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, stored)
}

// UpdateFlowDefinitionRequest is a flow definition save. BaseRevision is the
// revision the edit was based on, as the flow's GET or list returned it. It is
// required: a save without it is refused with 428, and one based on a revision
// the flow no longer has is refused with 409 and the flow as it now stands.
type UpdateFlowDefinitionRequest struct {
	flow.FlowDefinition
	BaseRevision string `json:"base_revision"`
}

// MarshalJSON writes the definition's fields and base_revision. The embedded
// FlowDefinition's MarshalJSON is promoted to this type and would leave
// base_revision out, so a client marshalling the request would send a save
// the server refuses with 428.
func (r UpdateFlowDefinitionRequest) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		flow.FlowDefinitionFields
		BaseRevision string `json:"base_revision"`
	}{r.Fields(), r.BaseRevision})
}

// FlowChangedResponse answers a flow save made against an older read: why it
// was refused, and the flow as it now stands, so the person can reload it or
// save their version over it.
type FlowChangedResponse struct {
	Code    string             `json:"code"`
	Error   string             `json:"error"`
	Current *bstore.StoredFlow `json:"current"`
}

// HandleUpdateFlowDefinition replaces an existing project flow definition.
func (s *Server) HandleUpdateFlowDefinition(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageAutomation); err != nil {
		return err
	}
	projectID := c.Param("id")
	flowID := c.Param("flowId")
	if s.FlowDefStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "flow store not configured"})
	}
	if isBuiltInFlowID(flowID) {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "cannot modify a built-in flow"})
	}

	var req UpdateFlowDefinitionRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.BaseRevision == "" {
		// Only a client older than the revision check sends a save without
		// one. Its message names the fix.
		return c.JSON(http.StatusPreconditionRequired, ErrorResponse{
			Error: "this version of the app cannot save flows; update it, then save again",
		})
	}
	def := req.FlowDefinition
	def.ID = flowID // path wins over body
	def.Source = "project"
	if err := def.Validate(); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.checkFlowLimits(&def); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	ctx := c.Request().Context()
	if err := s.FlowDefStore.Update(ctx, projectID, &def, req.BaseRevision); err != nil {
		if errors.Is(err, bstore.ErrFlowDefNotFound) {
			return c.JSON(http.StatusNotFound, ErrorResponse{Error: "this flow was deleted after it was read"})
		}
		if !errors.Is(err, bstore.ErrFlowDefChanged) {
			return serverErr(c, err)
		}
		current, gerr := s.FlowDefStore.Get(ctx, projectID, flowID)
		if errors.Is(gerr, bstore.ErrFlowDefNotFound) {
			return c.JSON(http.StatusNotFound, ErrorResponse{Error: "this flow was deleted after it was read"})
		}
		if gerr != nil {
			return serverErr(c, gerr)
		}
		return c.JSON(http.StatusConflict, FlowChangedResponse{
			Code:    "flow_changed",
			Error:   "this flow was saved by someone else after it was read; the current flow is attached",
			Current: current,
		})
	}
	stored, err := s.FlowDefStore.Get(c.Request().Context(), projectID, flowID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, stored)
}

// HandleDeleteFlowDefinition removes a project flow definition.
func (s *Server) HandleDeleteFlowDefinition(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageAutomation); err != nil {
		return err
	}
	projectID := c.Param("id")
	flowID := c.Param("flowId")
	if s.FlowDefStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "flow store not configured"})
	}
	if isBuiltInFlowID(flowID) {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "cannot delete a built-in flow"})
	}
	if err := s.FlowDefStore.Delete(c.Request().Context(), projectID, flowID); err != nil {
		if errors.Is(err, bstore.ErrFlowDefNotFound) {
			return c.JSON(http.StatusNotFound, ErrorResponse{Error: "flow not found"})
		}
		return serverErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// checkFlowLimits refuses a definition with a step the server does not run
// (service.FlowService.CheckFlow), so the person who saves it sees why.
func (s *Server) checkFlowLimits(def *flow.FlowDefinition) error {
	if s.Services != nil && s.Services.Flow != nil {
		return s.Services.Flow.CheckFlow(def)
	}
	return service.NewFlowService(nil, nil, s.ToolRegistry).CheckFlow(def)
}

func isBuiltInFlowID(flowID string) bool {
	return service.IsBuiltInFlow(flowID)
}
