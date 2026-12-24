package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// addProjectCreatorMembership makes the user who created a project a member of
// it, with a review-capable role. Without this, a wizard/API-created project has
// zero project members, so governed review has no one to assign to and the
// creator (typically the workspace owner) never sees pending review — the
// onboarding gap this closes. An existing membership is left untouched. A
// workspace with no review-capable role template is logged, and is no error:
// trying again would not find one.
func (s *Server) addProjectCreatorMembership(ctx context.Context, workspaceID, projectID, userID string) error {
	if s.AuthStore == nil || workspaceID == "" || projectID == "" || userID == "" {
		return nil
	}
	if _, err := s.AuthStore.GetProjectMembership(ctx, projectID, userID); err == nil {
		return nil // already a member (e.g. re-entrant create)
	}
	roleID, err := s.reviewCapableRoleTemplate(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("project creator membership: read the role templates: %w", err)
	}
	if roleID == "" {
		slog.WarnContext(ctx, "project creator membership: no review-capable role template",
			"project", projectID, "workspace", workspaceID)
		return nil
	}
	pm := &platauth.ProjectMembership{
		ProjectID:   projectID,
		UserID:      userID,
		RoleID:      roleID,
		WorkspaceID: workspaceID,
	}
	if err := s.AuthStore.AddProjectMember(ctx, pm); err != nil {
		// Another request may have added the member since the read above.
		if _, gerr := s.AuthStore.GetProjectMembership(ctx, projectID, userID); gerr == nil {
			return nil
		}
		return fmt.Errorf("project creator membership: add %s to project %s: %w", userID, projectID, err)
	}
	return nil
}

// reviewCapableRoleTemplate resolves a workspace role template for a project
// creator: the built-in "project-admin" (full control) when present, else the
// first template carrying PermReview. It returns "" when none qualifies.
func (s *Server) reviewCapableRoleTemplate(ctx context.Context, workspaceID string) (string, error) {
	templates, err := s.AuthStore.ListRoleTemplates(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	reviewRole := ""
	for _, rt := range templates {
		if rt.Name == "project-admin" {
			return rt.ID, nil
		}
		if reviewRole == "" && rt.Permissions.Has(platauth.PermReview) {
			reviewRole = rt.ID
		}
	}
	return reviewRole, nil
}

// ProjectMemberRequest is the request body for adding or updating a project member.
type ProjectMemberRequest struct {
	UserID    string   `json:"user_id"`
	RoleID    string   `json:"role_id"`
	Languages []string `json:"languages,omitempty"` // empty = all languages
	// Coordinates binds the member to a region of the project's context space —
	// a partial point, empty meaning the whole space. Combined with a
	// coordinate-scoped role it is what makes this member a custodian of that
	// region: `{"brand": "acme", "channel": "support"}`.
	Coordinates map[string]string `json:"coordinates,omitempty"`
}

// requireGrantWithinReach refuses a grant of custody the caller does not hold
// themselves.
//
// Without it, the coordinate model would open an escalation it also created: a
// custodian of one brand whose role carries manage_members holds that power
// bounded to their brand, and could hand somebody else custody of a different
// one. Delegation cannot exceed the grantor, so the region being granted must
// lie inside the region the caller reaches. An unbounded caller — the workspace
// owner — grants anywhere, as before.
func (s *Server) requireGrantWithinReach(c *echo.Context, coords platauth.CoordinateFilter) error {
	if coords.Unconstrained() {
		// Granting no region grants no custody, so there is nothing to exceed.
		return nil
	}
	reach := callerReach(c)
	if reach.Reaches(coords) {
		return nil
	}
	s.emitAuthzDenied(c, platauth.PermManageMembers, "grant_outside_custody")
	return deny(c, "cannot grant custody outside your own: "+coords.String())
}

// coordinatesFrom validates a request's region and returns it as a filter. Axis
// names and values are required to be non-empty: a half-written axis would
// silently widen custody, since an axis a filter does not name is an axis it
// does not constrain.
func coordinatesFrom(raw map[string]string) (platauth.CoordinateFilter, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(platauth.CoordinateFilter, len(raw))
	for axis, value := range raw {
		axis, value = strings.TrimSpace(axis), strings.TrimSpace(value)
		if axis == "" || value == "" {
			return nil, errors.New("coordinates must name a non-empty axis and value")
		}
		out[axis] = value
	}
	return out, nil
}

// projectMember is a project membership with the name of the person who holds
// it.
type projectMember struct {
	*platauth.ProjectMembership
	User memberUser `json:"user"`
}

// HandleListProjectMembers returns all members of a project. Requires
// PermViewContent.
func (s *Server) HandleListProjectMembers(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}

	projectID := projectParam(c)
	ctx := c.Request().Context()

	members, err := s.AuthStore.ListProjectMembers(ctx, projectID)
	if err != nil {
		return serverErr(c, err)
	}
	named := make([]projectMember, 0, len(members))
	for _, m := range members {
		named = append(named, projectMember{ProjectMembership: m, User: s.memberUser(ctx, m.UserID)})
	}
	return c.JSON(http.StatusOK, named)
}

// HandleAddProjectMember adds a member to a project. Requires PermManageMembers.
func (s *Server) HandleAddProjectMember(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	var req ProjectMemberRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.UserID == "" || req.RoleID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "user_id and role_id are required"})
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	projectID := projectParam(c)

	// Verify the role template exists in this workspace.
	if _, err := s.AuthStore.GetRoleTemplate(c.Request().Context(), workspaceID, req.RoleID); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid role_id"})
	}

	coords, err := coordinatesFrom(req.Coordinates)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	// Members are free and uncapped; custody is not. This is the only place a
	// plan meters people.
	if err := s.requireGrantWithinReach(c, coords); err != nil {
		return err
	}
	if err := s.guardCustodianSeat(c, projectID, req.RoleID, coords, req.UserID); err != nil {
		return err
	}

	pm := &platauth.ProjectMembership{
		ProjectID:   projectID,
		UserID:      req.UserID,
		RoleID:      req.RoleID,
		WorkspaceID: workspaceID,
		Languages:   req.Languages,
		Coordinates: coords,
	}

	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventMemberAdded,
		ProjectID:    projectID,
		ResourceType: "project_member",
		ResourceID:   req.UserID,
		Data: map[string]string{
			"role_id": req.RoleID,
			"scope":   "project",
			// The region is part of what was granted, so it belongs in the audit
			// line beside the role — "added as reviewer" and "added as reviewer
			// for acme support" are different grants.
			"coordinates": coords.String(),
		},
	})
	err = s.AuthStore.AddProjectMember(ctx, pm)
	audit.done(err)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, pm)
}

// HandleUpdateProjectMember updates a project member's role or language scope.
// Requires PermManageMembers.
func (s *Server) HandleUpdateProjectMember(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	var req ProjectMemberRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	projectID := projectParam(c)
	userID := c.Param("uid")

	if req.RoleID != "" {
		// Verify the role template exists.
		if _, err := s.AuthStore.GetRoleTemplate(c.Request().Context(), workspaceID, req.RoleID); err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid role_id"})
		}
	}

	coords, err := coordinatesFrom(req.Coordinates)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.requireGrantWithinReach(c, coords); err != nil {
		return err
	}
	if err := s.guardCustodianSeat(c, projectID, req.RoleID, coords, userID); err != nil {
		return err
	}

	pm := &platauth.ProjectMembership{
		ProjectID:   projectID,
		UserID:      userID,
		RoleID:      req.RoleID,
		WorkspaceID: workspaceID,
		Languages:   req.Languages,
		Coordinates: coords,
	}

	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventMemberRoleChanged,
		ProjectID:    projectID,
		ResourceType: "project_member",
		ResourceID:   userID,
		After: map[string]string{
			"role_id":     req.RoleID,
			"scope":       "project",
			"coordinates": coords.String(),
		},
	})
	err = s.AuthStore.UpdateProjectMember(ctx, pm)
	audit.done(err)
	if err != nil {
		return notFoundOr(c, err, "project member")
	}
	return c.JSON(http.StatusOK, pm)
}

// HandleRemoveProjectMember removes a member from a project. Requires PermManageMembers.
func (s *Server) HandleRemoveProjectMember(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	projectID := projectParam(c)
	userID := c.Param("uid")

	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventMemberRemoved,
		ProjectID:    projectID,
		ResourceType: "project_member",
		ResourceID:   userID,
		Data:         map[string]string{"scope": "project"},
	})
	err := s.AuthStore.RemoveProjectMember(ctx, projectID, userID)
	audit.done(err)
	if err != nil {
		return notFoundOr(c, err, "project member")
	}
	return c.NoContent(http.StatusNoContent)
}
