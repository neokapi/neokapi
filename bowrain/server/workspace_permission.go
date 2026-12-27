package server

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// The workspace routes registered before ProjectAccessMiddleware (members,
// invites, roles, groups, deny rules, role overrides, separation of duties,
// API tokens and the workspace itself) carry no resolved principal. They
// judge the caller with requireWorkspacePermission, which resolves what the
// caller may do on the workspace each time it is called.

// callerWorkspace resolves the request's principal on the workspace as the
// access middleware resolves it: the workspace role with the workspace's
// override of it, minus the deny rules that reach the caller, narrowed by an
// API token's scopes. What the plan suspends is among them, because these routes
// are about what people have, and an admin keeps the right to take it away on a
// plan where only the owner edits. When it cannot answer it writes the response (403 for a
// token whose scopes do not parse, 503 for a failed read) and returns
// errAnswered.
func (s *Server) callerWorkspace(c *echo.Context) (principal.Principal, error) {
	userID, _ := c.Get("user_id").(string)
	wsID, _ := c.Get("workspace_id").(string)
	role, _ := c.Get("workspace_role").(platauth.Role)
	ctx := c.Request().Context()
	p, err := s.resolvePrincipal(ctx, requestPrincipal(c, principal.Request{
		UserID: userID, WorkspaceID: wsID, Role: role, Stored: true,
	}))
	switch {
	case errors.Is(err, principal.ErrUnreadableScope):
		_ = c.JSON(http.StatusForbidden, ErrorResponse{
			Error: "the api token's scopes cannot be read; issue a new token", Code: codeTokenScopesUnreadable,
		})
		return p, errAnswered
	case principal.Unresolved(err):
		return p, permissionsUnavailable(c, err)
	case err != nil:
		// No standing in the workspace: the principal holds nothing.
		p.Workspace, p.Project = 0, 0
	}
	return p, nil
}

// requireWorkspacePermission refuses a caller that does not hold perm on the
// workspace, with the 403 requirePermission gives. It returns errAnswered,
// or errAccessDenied, once it has written a response.
func (s *Server) requireWorkspacePermission(c *echo.Context, perm platauth.Permission) error {
	p, err := s.callerWorkspace(c)
	if err != nil {
		return err
	}
	if !p.Workspace.Has(perm) {
		s.emitAuthzDenied(c, perm, "insufficient_permissions")
		return deny(c, "insufficient workspace permissions")
	}
	return nil
}
