package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/billing"
	platagent "github.com/neokapi/neokapi/bowrain/core/agent"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/service"
)

// ---------------------------------------------------------------------------
// Conversations
// ---------------------------------------------------------------------------

type createConversationRequest struct {
	ProjectID string `json:"project_id"`
	Title     string `json:"title"`
}

// HandleCreateBravoConversation creates a new @bravo conversation.
func (s *Server) HandleCreateBravoConversation(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}

	userID := c.Get("user_id").(string)
	wsID := c.Get("workspace_id").(string)

	var req createConversationRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}

	conv, err := s.AgentService.CreateConversation(c.Request().Context(), wsID, userID, req.ProjectID, req.Title)
	if err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusCreated, conv)
}

// conversationOwner is the caller, in the request's workspace: the only owner
// whose conversations a request can reach.
func conversationOwner(c *echo.Context) platagent.Owner {
	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	return platagent.Owner{WorkspaceID: wsID, UserID: userID}
}

// callersConversation loads the conversation the path names when the caller
// owns it in this workspace. Any other conversation answers 404, the same as
// one that does not exist, and the error is errAnswered.
func (s *Server) callersConversation(c *echo.Context) (*platagent.Conversation, error) {
	conv, err := s.AgentService.GetConversation(c.Request().Context(), conversationOwner(c), c.Param("id"))
	if errors.Is(err, platagent.ErrConversationNotFound) {
		_ = apiErr(c, http.StatusNotFound, "conversation not found")
		return nil, errAnswered
	}
	if err != nil {
		_ = serverErr(c, err)
		return nil, errAnswered
	}
	return conv, nil
}

// agentErr answers a service error: a conversation or tool call the caller
// does not own is 404, anything else a server error.
func agentErr(c *echo.Context, err error) error {
	if errors.Is(err, platagent.ErrConversationNotFound) {
		return apiErr(c, http.StatusNotFound, "conversation not found")
	}
	if errors.Is(err, platagent.ErrToolCallNotFound) {
		return apiErr(c, http.StatusNotFound, "tool call not found")
	}
	return serverErr(c, err)
}

// HandleListBravoConversations lists conversations for the current user.
func (s *Server) HandleListBravoConversations(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusOK, map[string]any{"conversations": []any{}, "total": 0})
	}

	userID := c.Get("user_id").(string)
	wsID := c.Get("workspace_id").(string)

	limit, _ := strconv.Atoi(c.QueryParam("limit"))
	offset, _ := strconv.Atoi(c.QueryParam("offset"))

	convs, total, err := s.AgentService.ListConversations(c.Request().Context(), wsID, userID, limit, offset)
	if err != nil {
		return serverErr(c, err)
	}

	// Force empty array instead of null in JSON.
	if convs == nil {
		return c.JSON(http.StatusOK, map[string]any{
			"conversations": []any{},
			"total":         0,
		})
	}

	return c.JSON(http.StatusOK, map[string]any{
		"conversations": convs,
		"total":         total,
	})
}

// HandleGetBravoConversation gets a conversation with recent messages.
func (s *Server) HandleGetBravoConversation(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}

	conv, err := s.callersConversation(c)
	if err != nil {
		return nil
	}

	// Fetch recent messages.
	msgs, err := s.AgentService.ListMessages(c.Request().Context(), conversationOwner(c), conv.ID, 50, 0)
	if err != nil {
		msgs = nil
	}

	return c.JSON(http.StatusOK, map[string]any{
		"conversation": conv,
		"messages":     msgs,
	})
}

// HandleDeleteBravoConversation deletes a conversation.
func (s *Server) HandleDeleteBravoConversation(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}

	if err := s.AgentService.DeleteConversation(c.Request().Context(), conversationOwner(c), c.Param("id")); err != nil {
		return agentErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Messages
// ---------------------------------------------------------------------------

type sendMessageRequest struct {
	Content string              `json:"content"`
	Mode    string              `json:"mode,omitempty"`    // "ask", "coworker", "bravo"
	Context *sendMessageContext `json:"context,omitempty"` // current workspace context
}

type sendMessageContext struct {
	ProjectID string `json:"projectId,omitempty"`
	Stream    string `json:"stream,omitempty"`
	ItemID    string `json:"itemId,omitempty"`
}

// HandleSendBravoMessage sends a message and returns the agent response.
// When Accept: text/event-stream is requested, streams SSE events.
// Otherwise, returns JSON with user + assistant messages.
func (s *Server) HandleSendBravoMessage(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}

	convID := c.Param("id")
	userID := c.Get("user_id").(string)

	var req sendMessageRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	if req.Content == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "content is required"})
	}
	// The conversation is checked before a session grant is written for it
	// or a stream is opened.
	if _, err := s.callersConversation(c); err != nil {
		return nil
	}

	// SSE streaming mode.
	accept := c.Request().Header.Get("Accept")
	if accept == "text/event-stream" {
		wsID, _ := c.Get("workspace_id").(string)
		wsRole := ""
		if r, ok := c.Get("workspace_role").(platauth.Role); ok {
			wsRole = string(r)
		}

		// The grant is established before the SSE headers go out, and both
		// because of what it is and because of where it was.
		//
		// What it is: a ceiling. CreateSessionGrantForMode intersects the
		// user's permissions with the mode's, and the middleware that reads it
		// treats a missing grant as "no restriction". A write that failed
		// therefore does not degrade the session, it un-restricts it — an
		// ask-mode conversation would run with the user's full write
		// permissions. So a failure has to stop the request.
		//
		// Where it was: after WriteHeader(200), where no status code can be
		// sent any more. Nothing in this block needs the SSE writer, so it
		// moves up to where failing is still possible.
		if s.SessionStore != nil && req.Mode != "" {
			userPerms := callerPermissions(c)
			if userPerms == 0 {
				userPerms = platauth.DefaultPermissionsForRole(platauth.Role(wsRole)).Permissions
			}
			userLangs := callerLanguages(c)
			grant := CreateSessionGrantForMode(convID, userID, platauth.AgentMode(req.Mode), userPerms, userLangs)
			if err := SetSessionGrant(c.Request().Context(), s.SessionStore, grant); err != nil {
				return serverErr(c, fmt.Errorf("store session grant: %w", err))
			}
			// Only now is there a grant to announce. This record used to be
			// written unconditionally, asserting a restriction that may never
			// have been persisted.
			s.emitAudit(c, auditEvent{
				Type:         platev.EventSessionGrantCreated,
				ResourceType: "session_grant",
				ResourceID:   convID,
				Data:         map[string]string{"mode": req.Mode, "permissions": grant.Permissions.String()},
			})
		}

		c.Response().Header().Set("Content-Type", "text/event-stream")
		c.Response().Header().Set("Cache-Control", "no-cache")
		c.Response().Header().Set("Connection", "keep-alive")
		c.Response().WriteHeader(http.StatusOK)

		sse := service.NewSSEWriter(c.Response())
		// Build context map from request.
		var bravoCtx map[string]string
		if req.Context != nil {
			bravoCtx = map[string]string{}
			if req.Context.ProjectID != "" {
				bravoCtx["project_id"] = req.Context.ProjectID
			}
			if req.Context.Stream != "" {
				bravoCtx["stream"] = req.Context.Stream
			}
			if req.Context.ItemID != "" {
				bravoCtx["item_id"] = req.Context.ItemID
			}
		}

		if err := s.AgentService.SendMessageStream(
			c.Request().Context(), convID, userID, wsID, wsRole, req.Content, req.Mode, bravoCtx, sse,
		); err != nil {
			slog.Error("bravo stream failed", "error", err)
			_ = sse.WriteEvent(service.SSEError, service.ErrorData{Error: err.Error()})
		}
		return nil
	}

	// JSON mode (backward-compatible with Phase 1 clients).
	userMsg, assistantMsg, err := s.AgentService.SendMessage(c.Request().Context(), conversationOwner(c), convID, req.Content)
	if err != nil {
		return agentErr(c, err)
	}

	return c.JSON(http.StatusOK, map[string]any{
		"user_message":      userMsg,
		"assistant_message": assistantMsg,
	})
}

// HandleListBravoMessages lists messages in a conversation.
func (s *Server) HandleListBravoMessages(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusOK, map[string]any{"messages": []any{}})
	}

	convID := c.Param("id")
	limit, _ := strconv.Atoi(c.QueryParam("limit"))
	offset, _ := strconv.Atoi(c.QueryParam("offset"))

	msgs, err := s.AgentService.ListMessages(c.Request().Context(), conversationOwner(c), convID, limit, offset)
	if err != nil {
		return agentErr(c, err)
	}

	return c.JSON(http.StatusOK, map[string]any{"messages": msgs})
}

// ---------------------------------------------------------------------------
// Tool call approval
// ---------------------------------------------------------------------------

// HandleApproveBravoToolCall approves a gated tool call.
func (s *Server) HandleApproveBravoToolCall(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}

	if err := s.AgentService.ApproveToolCall(c.Request().Context(), conversationOwner(c), c.Param("id"), c.Param("tcid")); err != nil {
		return agentErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "approved"})
}

// HandleDenyBravoToolCall denies a gated tool call.
func (s *Server) HandleDenyBravoToolCall(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}

	if err := s.AgentService.DenyToolCall(c.Request().Context(), conversationOwner(c), c.Param("id"), c.Param("tcid")); err != nil {
		return agentErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "denied"})
}

// ---------------------------------------------------------------------------
// Cancel
// ---------------------------------------------------------------------------

// HandleCancelBravoConversation cancels a running agent.
func (s *Server) HandleCancelBravoConversation(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}

	if err := s.AgentService.CancelConversation(c.Request().Context(), conversationOwner(c), c.Param("id")); err != nil {
		return agentErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "cancelled"})
}

// ---------------------------------------------------------------------------
// Mode
// ---------------------------------------------------------------------------

// HandleUpdateBravoMode updates the session grant mode for a conversation.
// Used for step-up prompting: when @bravo suggests switching modes, the frontend
// calls this endpoint to update the session grant without starting a new conversation.
func (s *Server) HandleUpdateBravoMode(c *echo.Context) error {
	if s.SessionStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "session store not configured"})
	}
	// A grant is written only for the caller's own conversation, and there
	// is none without the agent.
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}
	if _, err := s.callersConversation(c); err != nil {
		return nil
	}

	convID := c.Param("id")
	userID, _ := c.Get("user_id").(string)

	var req struct {
		Mode string `json:"mode"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}

	mode := platauth.AgentMode(req.Mode)
	if !platauth.ValidAgentModes[mode] {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid mode: must be ask, coworker, or voice"})
	}

	// Get the user's base permissions to create the new grant.
	wsRole := ""
	if r, ok := c.Get("workspace_role").(platauth.Role); ok {
		wsRole = string(r)
	}
	userPerms := callerPermissions(c)
	if userPerms == 0 {
		userPerms = platauth.DefaultPermissionsForRole(platauth.Role(wsRole)).Permissions
	}
	userLangs := callerLanguages(c)

	grant := CreateSessionGrantForMode(convID, userID, mode, userPerms, userLangs)
	if err := SetSessionGrant(c.Request().Context(), s.SessionStore, grant); err != nil {
		return c.JSON(http.StatusInternalServerError, ErrorResponse{Error: "failed to update session grant"})
	}
	s.emitAudit(c, auditEvent{
		Type:         platev.EventSessionGrantCreated,
		ResourceType: "session_grant",
		ResourceID:   convID,
		Data:         map[string]string{"mode": req.Mode, "permissions": grant.Permissions.String()},
	})

	return c.JSON(http.StatusOK, map[string]any{
		"mode":        req.Mode,
		"permissions": grant.Permissions.Strings(),
	})
}

// ---------------------------------------------------------------------------
// Config
// ---------------------------------------------------------------------------

// HandleGetBravoConfig returns the workspace agent config.
func (s *Server) HandleGetBravoConfig(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}

	wsID := c.Get("workspace_id").(string)
	cfg, err := s.AgentService.GetConfig(c.Request().Context(), wsID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, cfg)
}

// HandleUpdateBravoConfig updates the workspace agent config (admin/owner only).
func (s *Server) HandleUpdateBravoConfig(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}

	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}

	wsID := c.Get("workspace_id").(string)

	var cfg struct {
		Enabled         *bool    `json:"enabled"`
		AllowedTools    []string `json:"allowed_tools"`
		DeniedTools     []string `json:"denied_tools"`
		RequireApproval []string `json:"require_approval"`
		CodeExecEnabled *bool    `json:"code_exec_enabled"`
		MaxConcurrent   *int     `json:"max_concurrent"`
	}
	if err := c.Bind(&cfg); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}

	ctx := c.Request().Context()
	existing, err := s.AgentService.GetConfig(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}

	if cfg.Enabled != nil {
		existing.Enabled = *cfg.Enabled
	}
	if cfg.AllowedTools != nil {
		existing.AllowedTools = cfg.AllowedTools
	}
	if cfg.DeniedTools != nil {
		existing.DeniedTools = cfg.DeniedTools
	}
	if cfg.RequireApproval != nil {
		existing.RequireApproval = cfg.RequireApproval
	}
	if cfg.CodeExecEnabled != nil {
		existing.CodeExecEnabled = *cfg.CodeExecEnabled
	}
	if cfg.MaxConcurrent != nil {
		existing.MaxConcurrent = *cfg.MaxConcurrent
	}

	if err := s.AgentService.SaveConfig(ctx, existing); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, existing)
}

// ---------------------------------------------------------------------------
// Tools listing
// ---------------------------------------------------------------------------

// HandleListBravoTools lists available agent tools (respects policy).
func (s *Server) HandleListBravoTools(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusOK, map[string]any{"tools": []any{}})
	}

	wsID := c.Get("workspace_id").(string)
	tools, err := s.AgentService.ListAvailableTools(c.Request().Context(), wsID, agentToolNames())
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"tools": tools})
}

// agentToolNames returns all registered MCP agent tool names.
func agentToolNames() []string {
	return service.ToolNames()
}

// ---------------------------------------------------------------------------
// Usage
// ---------------------------------------------------------------------------

// HandleGetBravoUsage returns usage summary for the workspace.
// Query params: from, to (RFC3339 timestamps). Defaults to current month.
func (s *Server) HandleGetBravoUsage(c *echo.Context) error {
	if s.AgentService == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "agent not configured"})
	}

	wsID := c.Get("workspace_id").(string)

	now := time.Now().UTC()
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to := now

	if v := c.QueryParam("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			from = t
		}
	}
	if v := c.QueryParam("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			to = t
		}
	}

	summary, err := s.AgentService.GetUsageSummary(c.Request().Context(), wsID, from, to)
	if err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, summary)
}

// registerBravoRoutes registers all @bravo agent endpoints on a workspace group.
//
// The whole group is gated behind billing.FeatureBravo, which is dark by default
// (false on every plan; see billing/plans.go) — so @bravo is off for all
// workspaces at launch and can be enabled per-workspace via a control-plane
// feature override (for founder dogfooding) or by flipping the plan matrix once
// the runtime + billing guardrails are hardened. Un-entitled workspaces get a
// 403 upgrade_required from PlanGuard before reaching any handler.
func (s *Server) registerBravoRoutes(g *echo.Group, aiLimit echo.MiddlewareFunc) {
	bravo := g.Group("/bravo")
	bravo.Use(billing.PlanGuard(billing.FeatureBravo))

	bravo.POST("/conversations", s.HandleCreateBravoConversation)
	bravo.GET("/conversations", s.HandleListBravoConversations)
	bravo.GET("/conversations/:id", s.HandleGetBravoConversation)
	bravo.DELETE("/conversations/:id", s.HandleDeleteBravoConversation)

	// Message sending consumes credits and drives the LLM — per-IP throttle in
	// addition to QuotaGuard so a client cannot burst provider spend.
	bravo.POST("/conversations/:id/messages", s.HandleSendBravoMessage, aiLimit, billing.QuotaGuard(s.BillingStore))

	bravo.GET("/conversations/:id/messages", s.HandleListBravoMessages)
	bravo.PATCH("/conversations/:id/mode", s.HandleUpdateBravoMode)
	bravo.POST("/conversations/:id/tool-calls/:tcid/approve", s.HandleApproveBravoToolCall)
	bravo.POST("/conversations/:id/tool-calls/:tcid/deny", s.HandleDenyBravoToolCall)
	bravo.POST("/conversations/:id/cancel", s.HandleCancelBravoConversation)
	bravo.GET("/config", s.HandleGetBravoConfig)
	bravo.PUT("/config", s.HandleUpdateBravoConfig)
	bravo.GET("/tools", s.HandleListBravoTools)
	bravo.GET("/usage", s.HandleGetBravoUsage)
}
