package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// A workspace can change its owner in two steps: an owner makes another member an
// owner, and then changes their own role. A hand-over is both changes in one step:
// the member becomes the owner, and the former owner gets a role that changes
// neither the voice nor the terms. So it needs no further seat, and a read-only
// workspace accepts it, where a role cannot be changed (writesInReadOnly).

const (
	codeAlreadyOwner = "already_owner"

	handOverOwnerOnlyMessage = "only the owner can hand over the workspace, signed in or with an API token of full access"
)

// The roles that a former owner gets, in the workspace and in the projects where
// they are an editor. The page shows both before the owner confirms the change.
const (
	formerOwnerRole        = platauth.RoleMember
	formerOwnerProjectRole = "developer"
)

// HandOverResponse is a workspace's new owner, and the role of the former one.
type HandOverResponse struct {
	Owner           string        `json:"owner"`
	FormerOwnerRole platauth.Role `json:"former_owner_role"`
}

// HandleHandOver makes a member the owner in place of the caller.
// POST /api/v1/:ws/members/:uid/hand-over
func (s *Server) HandleHandOver(c *echo.Context) error {
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	if !actsAsOwner(c) {
		return s.refuseOwnerOnly(c, handOverOwnerOnlyMessage)
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	from, _ := c.Get("user_id").(string)
	to := c.Param("uid")

	// Every change that makes somebody an editor waits for this lock, so the
	// editors that are counted here are the ones that the change starts from.
	unlock, err := s.lockSeats(ctx, wsID)
	if err != nil {
		return seatsRefused(c, wsID, err)
	}
	defer unlock()
	workspace, err := s.AuthStore.GetWorkspace(ctx, wsID)
	if err != nil {
		return serverErr(c, fmt.Errorf("read the workspace's plan: %w", err))
	}
	change, err := s.planHandOver(ctx, wsID, workspace.Plan, from, to)
	if err != nil {
		return handOverRefused(c, wsID, err)
	}

	ctx, audit := s.stageAudit(ctx, c, auditEvent{
		Type:         platev.EventOwnerChanged,
		WorkspaceID:  wsID,
		ResourceType: "workspace_member",
		ResourceID:   to,
		Before:       map[string]string{"owner": from},
		After:        map[string]string{"owner": to, "former_owner_role": string(change.Role)},
		Data: map[string]string{
			"from_user": from, "from_name": s.personName(ctx, from),
			"to_user": to, "to_name": s.personName(ctx, to),
		},
	})
	err = s.AuthStore.HandOver(ctx, wsID, change)
	audit.done(err)
	if err != nil {
		return handOverRefused(c, wsID, err)
	}
	return c.JSON(http.StatusOK, HandOverResponse{Owner: to, FormerOwnerRole: change.Role})
}

// planHandOver returns the change that makes to the owner in place of from. A former
// owner who is still an editor, through a team or the role Member, needs a seat
// beside the new one (checkSeats).
func (s *Server) planHandOver(ctx context.Context, wsID, plan, from, to string) (auth.HandOver, error) {
	change := auth.HandOver{From: from, To: to, Role: formerOwnerRole}
	before, err := s.staffingOf(ctx, wsID)
	if err != nil {
		return change, err
	}
	role, member := before.access.Members[to]
	switch {
	case before.access.Members[from] != platauth.RoleOwner:
		return change, auth.ErrOwnerOnly
	case !member:
		return change, fmt.Errorf("membership not found: %w", sql.ErrNoRows)
	case role == platauth.RoleOwner:
		return change, auth.ErrAlreadyOwner
	}
	if change.ProjectRole, err = s.roleTemplateNamed(ctx, wsID, formerOwnerProjectRole); err != nil {
		return change, err
	}
	after := staffing{access: before.access.Clone(), projects: before.projects}
	after.access.Members[to] = platauth.RoleOwner
	after.access.Members[from] = change.Role
	for _, g := range before.access.GrantsOf(from) {
		if g.UserID == "" || change.ProjectRole == "" || !platauth.IsEditor(before.access.PermissionsOf(g.RoleID)) {
			continue
		}
		after.access.SetProjectRole(g.ProjectID, from, change.ProjectRole)
		if !slices.Contains(change.ProjectRoles, g.RoleID) {
			change.ProjectRoles = append(change.ProjectRoles, g.RoleID)
		}
	}
	return change, s.checkSeats(ctx, wsID, plan, before, after)
}

// handOverRefused writes the response for a hand-over that was not made.
func handOverRefused(c *echo.Context, wsID string, err error) error {
	switch {
	case errors.Is(err, auth.ErrOwnerOnly):
		// Another hand-over was made since the request was admitted.
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: handOverOwnerOnlyMessage, Code: codeOwnerOnly})
	case errors.Is(err, auth.ErrAlreadyOwner):
		return apiErr(c, http.StatusConflict, codeAlreadyOwner)
	case noFreeSeat(err):
		return seatsRefused(c, wsID, err)
	case noSuch(err):
		return notFoundOr(c, err, "membership")
	default:
		return serverErr(c, fmt.Errorf("hand over workspace %s: %w", wsID, err))
	}
}
