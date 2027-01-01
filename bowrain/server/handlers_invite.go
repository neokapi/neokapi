package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/applink"
	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/mailer"
	"github.com/neokapi/neokapi/bowrain/service"
)

// InviteRequest is the request body for creating an invitation.
type InviteRequest struct {
	Role    string `json:"role"`
	Email   string `json:"email,omitempty"`
	MaxUses int    `json:"max_uses"`
	TTLDays int    `json:"ttl_days"`
}

// HandleCreateInvite creates an invitation for the workspace.
// Admin/owner only.
func (s *Server) HandleCreateInvite(c *echo.Context) error {
	if s.Services == nil || s.Services.Auth == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "auth not configured"})
	}

	// Verify the calling user has admin or owner role.
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	var req InviteRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)

	role := platauth.Role(req.Role)
	if !platauth.ValidRoles[role] {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid role"})
	}
	may, err := s.rolesWithinCaller(c)
	if err != nil {
		return err
	}
	if err := s.requireRoleToGive(c, may, role); err != nil {
		return err
	}

	if err := s.requireRoom(c, workspaceID); err != nil {
		return err
	}

	maxUses := req.MaxUses
	if maxUses <= 0 {
		maxUses = 1
	}

	ttl := time.Duration(req.TTLDays) * 24 * time.Hour
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour // default 7 days
	}

	ctx := c.Request().Context()
	inv, err := s.Services.Auth.CreateInvite(ctx, workspaceID, userID, role, req.Email, maxUses, ttl)
	if err != nil {
		return serverErr(c, err)
	}
	s.emitAudit(c, auditEvent{
		Type:         platev.EventInviteCreated,
		WorkspaceID:  workspaceID,
		ResourceType: "invite",
		ResourceID:   inv.ID,
		Data:         map[string]string{"role": string(role)},
	})

	// Send invite email asynchronously if email is provided and mailer is configured.
	if inv.Email != "" && s.Mailer != nil {
		origin := s.mailOrigin(c)
		wsSlug := c.Param("ws")
		s.goContained(context.WithoutCancel(ctx), "invite email", func(ctx context.Context) {
			s.sendInviteEmail(ctx, inv, origin, wsSlug)
		})
	}

	return c.JSON(http.StatusCreated, inv)
}

// sendInviteEmail renders and sends a branded invite email. When the invited
// address already belongs to a Bowrain user, the email is rendered in that
// user's locale; unknown recipients get English.
func (s *Server) sendInviteEmail(ctx context.Context, inv *platauth.Invite, origin mailOrigin, workspaceName string) {
	joinURL := origin.linkFor(ctx, "invite email", applink.Join(inv.Code), "invite", inv.ID)
	if joinURL == "" {
		return
	}

	data := mailer.InviteData{
		WorkspaceName: workspaceName,
		Role:          string(inv.Role),
		JoinURL:       joinURL,
	}

	locale := ""
	if s.AuthStore != nil {
		if u, err := s.AuthStore.GetUserByEmail(ctx, inv.Email); err == nil && u != nil {
			locale = u.Locale
		}
	}

	if err := s.Mailer.SendInvite(ctx, inv.Email, locale, data); err != nil {
		slog.Info("failed to send invite email", "invite", inv.ID, "error", err)
	}
}

// HandleListInvites lists all invitations for the workspace.
func (s *Server) HandleListInvites(c *echo.Context) error {
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	if s.AuthStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "auth not configured"})
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	invites, err := s.AuthStore.ListInvites(ctx, workspaceID)
	if err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, invites)
}

// HandleDeleteInvite revokes an invitation. Admin/owner only.
func (s *Server) HandleDeleteInvite(c *echo.Context) error {
	if s.AuthStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "auth not configured"})
	}
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	inviteID := c.Param("id")
	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	err := s.AuthStore.DeleteInvite(ctx, wsID, inviteID)
	if errors.Is(err, auth.ErrInviteNotFound) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "invite not found"})
	}
	if err != nil {
		return serverErr(c, err)
	}
	s.emitAudit(c, auditEvent{
		Type:         platev.EventInviteRevoked,
		ResourceType: "invite",
		ResourceID:   inviteID,
	})

	return c.NoContent(http.StatusNoContent)
}

// HandleAcceptInvite accepts an invitation and joins the workspace.
// Any authenticated user can accept.
func (s *Server) HandleAcceptInvite(c *echo.Context) error {
	if s.Services == nil || s.Services.Auth == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "auth not configured"})
	}

	code := c.Param("code")
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "not authenticated"})
	}

	ctx := c.Request().Context()
	accepted, err := s.Services.Auth.AcceptInvite(ctx, code, userID)
	if refused, ok := errors.AsType[*service.NotAdmittedError](err); ok {
		return joinRefused(c, refused)
	}
	if err != nil {
		return refusedOr(c, http.StatusBadRequest, err)
	}
	// The route names no workspace, so the event takes the invitation's. The
	// invitation is recorded by its id: the code is what admits a member.
	s.emitAudit(c, auditEvent{
		Type:         platev.EventInviteAccepted,
		WorkspaceID:  accepted.WorkspaceID,
		ResourceType: "invite",
		ResourceID:   accepted.InviteID,
		Data:         map[string]string{"user_id": userID},
	})

	// The workspace and role travel back with the acceptance: the accepting
	// user has no other way to name what they just joined, and the client
	// confirms the join and switches to the workspace from this response.
	return c.JSON(http.StatusOK, AcceptInviteResponse{
		Status:        "joined",
		WorkspaceID:   accepted.WorkspaceID,
		WorkspaceSlug: accepted.WorkspaceSlug,
		WorkspaceName: accepted.WorkspaceName,
		Role:          string(accepted.Role),
	})
}

// AcceptInviteResponse confirms a redeemed invite. `status` is retained from
// the original shape; the rest is what the confirmation screen renders.
type AcceptInviteResponse struct {
	Status        string `json:"status"`
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceSlug string `json:"workspace_slug"`
	WorkspaceName string `json:"workspace_name"`
	Role          string `json:"role"`
}

// admitMember lets a person who accepts an invitation into a workspace. Nobody joins one
// that is read-only, or one that is full: the error is a *billing.ReadOnlyError or a
// *billing.MemberLimitError. It implements service.Admission.
func (s *Server) admitMember(ctx context.Context, wsID string) (joined func(), err error) {
	why, err := s.writeGate().Check(ctx, wsID)
	if err != nil {
		return nil, fmt.Errorf("read the workspace's plan: %w", err)
	}
	if why != nil {
		return nil, why
	}
	return s.holdRoom(ctx, wsID)
}

// joinRefused writes the response for an invitation that admitMember did not let through.
func joinRefused(c *echo.Context, err *service.NotAdmittedError) error {
	if limit, full := errors.AsType[*billing.MemberLimitError](err); full {
		return writeMemberLimit(c, limit, true)
	}
	why, readOnly := errors.AsType[*billing.ReadOnlyError](err)
	if !readOnly {
		return serverErr(c, err)
	}
	details := why.Details()
	details["joining"] = true
	return apierror.WriteSentence(c, http.StatusForbidden, apierror.CodeWorkspaceReadOnly, details)
}
