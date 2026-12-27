package server

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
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
	ownerRoleMessage = "only an owner can change what the owner's role allows"

	memberHoldsMoreMessage = "this member has workspace permissions that you do not have, so you cannot change or remove them"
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

// actsAsOwner reports whether the caller is an owner of the workspace whom no
// scope narrows: signed in themselves, or with an API token of full access. A
// workspace cannot lock itself, so its owners list and remove deny rules and
// set what a role holds, whatever the rules and the roles take from them.
func actsAsOwner(c *echo.Context) bool {
	if role, _ := c.Get("workspace_role").(platauth.Role); role != platauth.RoleOwner {
		return false
	}
	req := requestPrincipal(c, principal.Request{})
	if req.Tool != "" {
		return false
	}
	if req.TokenID == "" {
		return true
	}
	scopes, err := platauth.ParseScopesAt(req.Scopes, "")
	return err == nil && scopes.IsFullAccess
}

// requireRoleToChange refuses to change what a workspace role holds when it is
// not among may: its holders are people the caller may not change.
func (s *Server) requireRoleToChange(c *echo.Context, may []platauth.Role, role platauth.Role) error {
	if slices.Contains(may, role) {
		return nil
	}
	return s.refuseRole(c, role, "the role "+string(role)+" has workspace permissions that you do not have, so you cannot change it", ownerRoleMessage)
}

// requireRoleToGive refuses to give a workspace role that is not among may. A
// role that does not exist is left to the change itself to report. It returns
// errAnswered or errAccessDenied once it has written the response.
func (s *Server) requireRoleToGive(c *echo.Context, may []platauth.Role, role platauth.Role) error {
	if !platauth.ValidRoles[role] || slices.Contains(may, role) {
		return nil
	}
	return s.refuseRole(c, role, "the role "+string(role)+" has workspace permissions that you do not have, so you cannot give it", ownerOnlyMessage)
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
	return s.refuseRole(c, m.Role, memberHoldsMoreMessage, ownerOnlyMessage)
}

// refuseRole refuses to give, take or change role, with sentence for every
// reason but ownership, and ownerOnly for that.
func (s *Server) refuseRole(c *echo.Context, role platauth.Role, sentence, ownerOnly string) error {
	if caller, _ := c.Get("workspace_role").(platauth.Role); role != platauth.RoleOwner || caller == platauth.RoleOwner {
		return s.refuseChange(c, sentence)
	}
	return s.refuseOwnerOnly(c, ownerOnly)
}

// refuseOwnerOnly refuses what only an owner can do, in a sentence that says
// what it is.
func (s *Server) refuseOwnerOnly(c *echo.Context, sentence string) error {
	s.emitAuthzDenied(c, 0, "owner_only")
	_ = c.JSON(http.StatusForbidden, ErrorResponse{Error: sentence, Code: codeOwnerOnly})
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
