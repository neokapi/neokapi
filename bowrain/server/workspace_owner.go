package server

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A workspace role is given and taken only by somebody who holds what it holds
// on the workspace, with the workspace's override of the role: whoever adds a
// member, invites one, changes a role or removes a member. A token limited to a
// language or a region holds no workspace role. Ownership is given and taken
// only by an owner. The handlers check this first for an early answer; the
// store holds it, and keeps the last owner, in the same statement as the
// change. An invitation is judged when it is made.

const (
	codeOwnerOnly    = "owner_only"
	codeLastOwner    = "last_owner"
	ownerOnlyMessage = "only an owner can make someone an owner or change an owner's membership"

	memberHoldsMoreMessage = "this member holds more in the workspace than you do, so you cannot change or remove them"
)

// rolesWithinCaller are the workspace roles the caller may give, and whose
// holders they may change or remove. It returns errAnswered once it has written
// a response.
func (s *Server) rolesWithinCaller(c *echo.Context) ([]platauth.Role, error) {
	own, err := s.callerGrants(c, "")
	if err != nil {
		return nil, err
	}
	workspaceID, _ := c.Get("workspace_id").(string)
	caller, _ := c.Get("workspace_role").(platauth.Role)
	may := make([]platauth.Role, 0, len(platauth.WorkspaceRoles))
	for _, role := range platauth.WorkspaceRoles {
		if role == platauth.RoleOwner && caller != platauth.RoleOwner {
			continue
		}
		holds, err := s.principals().RoleGrant(c.Request().Context(), workspaceID, role)
		if err != nil {
			return nil, permissionsUnavailable(c, err)
		}
		if own.judge(holds) == nil {
			may = append(may, role)
		}
	}
	return may, nil
}

// requireRoleToGive refuses to give a workspace role that is not among may. A
// role that does not exist is left to the change itself to report. It returns
// errAnswered or errAccessDenied once it has written the response.
func (s *Server) requireRoleToGive(c *echo.Context, may []platauth.Role, role platauth.Role) error {
	if !platauth.ValidRoles[role] || slices.Contains(may, role) {
		return nil
	}
	return s.refuseRole(c, role, "the role "+string(role)+" holds more in the workspace than you do, so you cannot give it")
}

// requireMemberToChange refuses a change to the member userID when their role
// is not among may. A member who is not in the workspace is left to the change
// itself to report. It returns errAnswered or errAccessDenied once it has
// written the response.
func (s *Server) requireMemberToChange(c *echo.Context, may []platauth.Role, workspaceID, userID string) error {
	m, err := s.AuthStore.GetMembership(c.Request().Context(), workspaceID, userID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && m == nil) {
		return nil
	}
	if err != nil {
		return permissionsUnavailable(c, err)
	}
	if slices.Contains(may, m.Role) {
		return nil
	}
	return s.refuseRole(c, m.Role, memberHoldsMoreMessage)
}

// refuseRole refuses to give or take role, with sentence for every reason but
// ownership.
func (s *Server) refuseRole(c *echo.Context, role platauth.Role, sentence string) error {
	if caller, _ := c.Get("workspace_role").(platauth.Role); role != platauth.RoleOwner || caller == platauth.RoleOwner {
		return s.refuseChange(c, sentence)
	}
	s.emitAuthzDenied(c, 0, "owner_only")
	_ = c.JSON(http.StatusForbidden, ErrorResponse{Error: ownerOnlyMessage, Code: codeOwnerOnly})
	return errAnswered
}

// memberChangeRefused answers the store's refusal of a membership change: a
// member whose role the caller may not change (403), or a change that would
// leave the workspace with no owner (409). It reports whether err was one.
func memberChangeRefused(c *echo.Context, err error) bool {
	switch {
	case errors.Is(err, auth.ErrOwnerOnly):
		_ = c.JSON(http.StatusForbidden, ErrorResponse{Error: ownerOnlyMessage, Code: codeOwnerOnly})
	case errors.Is(err, auth.ErrRoleBeyond):
		_ = deny(c, memberHoldsMoreMessage)
	case errors.Is(err, auth.ErrLastOwner):
		_ = c.JSON(http.StatusConflict, ErrorResponse{
			Error: "the workspace must keep an owner: make another member an owner first", Code: codeLastOwner,
		})
	default:
		return false
	}
	return true
}
