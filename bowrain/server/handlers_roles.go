package server

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/id"
)

// requireGrantWithinCaller refuses a role template or role override that would
// grant a permission the caller does not hold on the workspace. What the
// caller holds is resolved as the access middleware resolves it: the workspace
// role with the workspace's override of it, minus the deny rules that reach
// the caller, narrowed by an API token's scopes and an agent session's grant.
// Permissions that cannot be read are a 503, and nothing is granted. It
// returns errAnswered once it has written a response.
func (s *Server) requireGrantWithinCaller(c *echo.Context, perms platauth.Permission) error {
	userID, _ := c.Get("user_id").(string)
	wsID, _ := c.Get("workspace_id").(string)
	role, _ := c.Get("workspace_role").(platauth.Role)
	plan, _ := c.Get("workspace_plan").(string)
	ctx := c.Request().Context()
	p, err := s.resolvePrincipal(ctx, requestPrincipal(c, principal.Request{
		UserID: userID, WorkspaceID: wsID, Role: role, Plan: plan,
	}))
	switch {
	case errors.Is(err, principal.ErrUnreadableScope):
		_ = c.JSON(http.StatusForbidden, ErrorResponse{
			Error: "the api token's scopes cannot be read; issue a new token", Code: codeTokenScopesUnreadable,
		})
		return errAnswered
	case principal.Unresolved(err):
		return permissionsUnavailable(c, err)
	}
	held := p.Workspace
	if err != nil {
		held = 0 // no standing in the workspace
	}
	if sessionID, _ := c.Get("bravo_session_id").(string); sessionID != "" {
		var grant *platauth.SessionGrant
		var gerr error
		if s.SessionStore != nil {
			grant, gerr = GetSessionGrant(ctx, s.SessionStore, sessionID)
		}
		if gerr != nil || grant == nil {
			held = 0 // a session whose grant cannot be found holds nothing
		} else {
			held = narrowBySession(p, sessionID, grant, "").Workspace
		}
	}
	if !held.Has(perms) {
		s.emitAuthzDenied(c, perms&^held, "grant_beyond_own")
		_ = c.JSON(http.StatusForbidden, ErrorResponse{Error: "cannot grant permissions beyond your own"})
		return errAnswered
	}
	return nil
}

// RoleTemplateRequest is the request body for creating or updating a role template.
type RoleTemplateRequest struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"` // permission names, e.g. ["translate", "review"]
	Position    int      `json:"position"`
}

// HandleListRoleTemplates returns all role templates for the workspace.
func (s *Server) HandleListRoleTemplates(c *echo.Context) error {
	if err := s.requireWorkspacePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	workspaceID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	templates, err := s.AuthStore.ListRoleTemplates(ctx, workspaceID)
	if err != nil {
		return serverErr(c, err)
	}

	// Convert to response with permission names instead of bitmask.
	type roleTemplateResponse struct {
		*platauth.RoleTemplate
		PermissionNames []string `json:"permission_names"`
	}
	result := make([]roleTemplateResponse, len(templates))
	for i, rt := range templates {
		result[i] = roleTemplateResponse{
			RoleTemplate:    rt,
			PermissionNames: rt.Permissions.Strings(),
		}
	}
	return c.JSON(http.StatusOK, result)
}

// HandleCreateRoleTemplate creates a custom role template. Admin/owner only.
func (s *Server) HandleCreateRoleTemplate(c *echo.Context) error {
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	var req RoleTemplateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Name == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name is required"})
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	perms := platauth.ParsePermissions(req.Permissions)
	if err := s.requireGrantWithinCaller(c, perms); err != nil {
		return err
	}

	rt := &platauth.RoleTemplate{
		WorkspaceID: workspaceID,
		Name:        req.Name,
		DisplayName: req.DisplayName,
		Description: req.Description,
		Permissions: perms,
		Position:    req.Position,
	}

	// The id is minted here rather than by the store, so the audit event
	// staged on the write can name it.
	rt.ID = id.New()
	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventRoleTemplateCreated,
		ResourceType: "role_template",
		ResourceID:   rt.ID,
		Data:         map[string]string{"name": rt.Name},
		After:        map[string]string{"permissions": rt.Permissions.String()},
	})
	err := s.AuthStore.CreateRoleTemplate(ctx, rt)
	audit.done(err)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, rt)
}

// HandleUpdateRoleTemplate updates a role template. Admin/owner only.
func (s *Server) HandleUpdateRoleTemplate(c *echo.Context) error {
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	var req RoleTemplateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	roleID := c.Param("rid")

	ctx := c.Request().Context()
	rt, err := s.AuthStore.GetRoleTemplate(ctx, workspaceID, roleID)
	if err != nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "role template not found"})
	}
	beforePerms := rt.Permissions.String()

	if req.Name != "" {
		rt.Name = req.Name
	}
	if req.DisplayName != "" {
		rt.DisplayName = req.DisplayName
	}
	if req.Description != "" {
		rt.Description = req.Description
	}
	if len(req.Permissions) > 0 {
		perms := platauth.ParsePermissions(req.Permissions)
		if err := s.requireGrantWithinCaller(c, perms); err != nil {
			return err
		}
		rt.Permissions = perms
	}
	rt.Position = req.Position

	ctx, audit := s.stageAudit(ctx, c, auditEvent{
		Type:         platev.EventRoleTemplateUpdated,
		ResourceType: "role_template",
		ResourceID:   rt.ID,
		Data:         map[string]string{"name": rt.Name},
		Before:       map[string]string{"permissions": beforePerms},
		After:        map[string]string{"permissions": rt.Permissions.String()},
	})
	err = s.AuthStore.UpdateRoleTemplate(ctx, rt)
	audit.done(err)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, rt)
}

// HandleDeleteRoleTemplate deletes a custom (non-builtin) role template. Admin/owner only.
func (s *Server) HandleDeleteRoleTemplate(c *echo.Context) error {
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	roleID := c.Param("rid")

	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventRoleTemplateDeleted,
		ResourceType: "role_template",
		ResourceID:   roleID,
	})
	err := s.AuthStore.DeleteRoleTemplate(ctx, workspaceID, roleID)
	audit.done(err)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	return c.NoContent(http.StatusNoContent)
}
