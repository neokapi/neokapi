package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// A workspace can change its owner in two steps: an owner makes another member an
// owner, and then changes their own role. A hand-over is both changes in one step:
// the member becomes the owner, and the former owner gets a role that changes
// neither the voice nor the terms. The new owner can give them another one. A
// read-only workspace accepts a hand-over, where a role cannot be changed
// (writesInReadOnly).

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

	change, err := s.planHandOver(ctx, wsID, from, to)
	if err != nil {
		return serverErr(c, err)
	}

	ctx, audit := s.stageAudit(ctx, c, auditEvent{
		Type:         platev.EventOwnerChanged,
		WorkspaceID:  wsID,
		ResourceType: "workspace_member",
		ResourceID:   to,
		Before:       map[string]string{"owner": from},
		After:        map[string]string{"owner": to, "former_owner_role": string(change.Role)},
		Data:         map[string]string{"from_user": from, "to_user": to},
	})
	err = s.AuthStore.HandOver(ctx, wsID, change)
	audit.done(err)
	if err != nil {
		return handOverRefused(c, wsID, err)
	}
	return c.JSON(http.StatusOK, HandOverResponse{Owner: to, FormerOwnerRole: change.Role})
}

// planHandOver returns the change that makes to the owner in place of from.
func (s *Server) planHandOver(ctx context.Context, wsID, from, to string) (auth.HandOver, error) {
	change := auth.HandOver{From: from, To: to, Role: formerOwnerRole}
	roles, err := s.AuthStore.ListRoleTemplates(ctx, wsID)
	if err != nil {
		return change, fmt.Errorf("read the role templates: %w", err)
	}
	for _, role := range roles {
		switch {
		case role.Name == formerOwnerProjectRole:
			change.ProjectRole = role.ID
		case platauth.IsEditor(role.Permissions):
			change.ProjectRoles = append(change.ProjectRoles, role.ID)
		}
	}
	if change.ProjectRole == "" {
		// A workspace without that role has nothing to give in place of the others.
		change.ProjectRoles = nil
	}
	return change, nil
}

// handOverRefused writes the response for a hand-over that was not made.
func handOverRefused(c *echo.Context, wsID string, err error) error {
	switch {
	case errors.Is(err, auth.ErrOwnerOnly):
		// Another hand-over was made since the request was admitted.
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: handOverOwnerOnlyMessage, Code: codeOwnerOnly})
	case errors.Is(err, auth.ErrAlreadyOwner):
		return apiErr(c, http.StatusConflict, codeAlreadyOwner)
	case noSuch(err):
		return notFoundOr(c, err, "membership")
	default:
		return serverErr(c, fmt.Errorf("hand over workspace %s: %w", wsID, err))
	}
}
