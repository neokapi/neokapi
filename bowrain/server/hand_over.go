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
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// A workspace changes its owner in two steps: an owner makes another member an
// owner, and then changes their own role. On a plan with one editor, the first
// step would make a second one, so the server rejects it. There, both changes are
// one step: the member becomes the owner, and the former owner gets a role that
// changes neither the voice nor the terms.

const (
	codeHandOverOnFree   = "hand_over_on_free"
	codeAlreadyOwner     = "already_owner"
	codeFormerOwnerEdits = "former_owner_edits"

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

// HandleHandOver makes a member the owner in place of the caller, on a plan whose
// owner is the only editor.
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
	if !billing.OnlyOwnerEdits(billing.Plan(workspace.Plan)) {
		return apiErr(c, http.StatusConflict, codeHandOverOnFree)
	}
	change, err := s.planHandOver(ctx, wsID, from, to)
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

// errFormerOwnerEdits rejects a hand-over after which the former owner would still
// be an editor.
var errFormerOwnerEdits = errors.New("the former owner would still be an editor")

// planHandOver returns the change that makes to the owner in place of from. The
// workspace never has more editors after it than before.
func (s *Server) planHandOver(ctx context.Context, wsID, from, to string) (auth.HandOver, error) {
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
	had, err := before.editors(ctx)
	if err != nil {
		return change, err
	}
	has, err := after.editors(ctx)
	if err != nil {
		return change, err
	}
	if len(has) > len(had) {
		return change, errFormerOwnerEdits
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
	case errors.Is(err, errFormerOwnerEdits):
		return apiErr(c, http.StatusConflict, codeFormerOwnerEdits)
	case noSuch(err):
		return notFoundOr(c, err, "membership")
	default:
		return serverErr(c, fmt.Errorf("hand over workspace %s: %w", wsID, err))
	}
}
