package server

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// Ownership of a workspace is given and taken only by an owner. An admin who
// adds a member, invites one, changes a role or removes a member may neither
// make anyone an owner nor change or remove an owner. The store keeps the
// last owner: a change that would leave the workspace with none answers 409.

const (
	codeOwnerOnly = "owner_only"
	codeLastOwner = "last_owner"
)

// requireOwnerToGrantOwner refuses a caller who is not an owner when role is
// owner. It returns errAnswered once it has written the response.
func (s *Server) requireOwnerToGrantOwner(c *echo.Context, role platauth.Role) error {
	if role != platauth.RoleOwner {
		return nil
	}
	return s.requireOwnerCaller(c)
}

// requireOwnerToChangeMember refuses a caller who is not an owner when the
// member userID is an owner. A member who is not in the workspace is left to
// the change itself to report. It returns errAnswered once it has written
// the response.
func (s *Server) requireOwnerToChangeMember(c *echo.Context, workspaceID, userID string) error {
	m, err := s.AuthStore.GetMembership(c.Request().Context(), workspaceID, userID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && m == nil) {
		return nil
	}
	if err != nil {
		return permissionsUnavailable(c, err)
	}
	if m.Role != platauth.RoleOwner {
		return nil
	}
	return s.requireOwnerCaller(c)
}

func (s *Server) requireOwnerCaller(c *echo.Context) error {
	if role, _ := c.Get("workspace_role").(platauth.Role); role == platauth.RoleOwner {
		return nil
	}
	s.emitAuthzDenied(c, 0, "owner_only")
	_ = c.JSON(http.StatusForbidden, ErrorResponse{
		Error: "only an owner can make someone an owner or change an owner's membership", Code: codeOwnerOnly,
	})
	return errAnswered
}

// lastOwnerConflict answers the store's refusal to leave the workspace with
// no owner. It reports whether err was that refusal.
func lastOwnerConflict(c *echo.Context, err error) bool {
	if !errors.Is(err, auth.ErrLastOwner) {
		return false
	}
	_ = c.JSON(http.StatusConflict, ErrorResponse{
		Error: "the workspace must keep an owner: make another member an owner first", Code: codeLastOwner,
	})
	return true
}
