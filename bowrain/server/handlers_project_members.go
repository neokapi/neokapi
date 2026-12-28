package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// addProjectCreatorMembership makes the user who created a project a member of
// it, with a review-capable role, so that governed review has somebody to assign
// to. An existing membership is left untouched. A workspace with no
// review-capable role template is logged, and is no error: trying again would not
// find one.
//
// That role makes its holder an editor. A person who has no free seat for it gets
// the Developer role, which needs none: anybody may create a project, on every
// plan.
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
	workspace, err := s.AuthStore.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("project creator membership: read the workspace's plan: %w", err)
	}
	release, err := s.takeSeats(ctx, workspaceID, workspace.Plan, func(st *staffing) {
		st.projects = append(st.projects, projectID)
		st.access.SetProjectRole(projectID, userID, roleID)
	})
	switch {
	case err == nil:
		defer release()
	case noFreeSeat(err):
		if roleID, err = s.roleTemplateNamed(ctx, workspaceID, "developer"); err != nil || roleID == "" {
			return err
		}
	default:
		return fmt.Errorf("project creator membership: count the editors: %w", err)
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

// roleTemplateNamed returns the id of a workspace's role template, or "" for a
// workspace without it.
func (s *Server) roleTemplateNamed(ctx context.Context, workspaceID, name string) (string, error) {
	templates, err := s.AuthStore.ListRoleTemplates(ctx, workspaceID)
	if err != nil {
		return "", fmt.Errorf("read the role templates: %w", err)
	}
	for _, rt := range templates {
		if rt.Name == name {
			return rt.ID, nil
		}
	}
	return "", nil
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
	// coordinate-scoped role it is what makes this member an editor of that
	// region: `{"brand": "acme", "channel": "support"}`.
	Coordinates map[string]string `json:"coordinates,omitempty"`
}

// coordinatesFrom validates a request's region and returns it as a filter. Axis
// names and values are required to be non-empty: a half-written axis would
// silently widen the grant, since an axis a filter does not name is an axis it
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

// namedProjectMember is the form of a membership in every answer of these
// routes, so a screen shows the same name after a change as after a reload.
func (s *Server) namedProjectMember(ctx context.Context, pm *platauth.ProjectMembership) projectMember {
	return projectMember{ProjectMembership: pm, User: s.memberUser(ctx, pm.UserID)}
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
		named = append(named, s.namedProjectMember(ctx, m))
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
	if s.ContentStore != nil {
		if _, err := s.requestProject(c); err != nil {
			return err
		}
	}

	coords, err := coordinatesFrom(req.Coordinates)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	give, err := s.membershipGrant(c, req, coords)
	if err != nil {
		return err
	}
	if err := s.requireGrantWithinCaller(c, projectID, give); err != nil {
		return err
	}
	// Members are free. A role that changes the voice or the terms takes an
	// editor's seat.
	release, err := s.guardEditors(c, func(st *staffing) { st.access.SetProjectRole(projectID, req.UserID, req.RoleID) })
	if err != nil {
		return err
	}
	defer release()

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
	if errors.Is(err, auth.ErrRoleGone) {
		return s.memberUnchanged(c, err)
	}
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, s.namedProjectMember(ctx, pm))
}

// HandleUpdateProjectMember replaces a project member's role, languages and
// region: a request that leaves out the languages or the region gives all of
// them, and one without a role is refused. Requires PermManageMembers, and the
// caller holds both what the member had and what they get.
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

	if req.RoleID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "role_id is required"})
	}
	coords, err := coordinatesFrom(req.Coordinates)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	give, err := s.membershipGrant(c, req, coords)
	if err != nil {
		return err
	}
	own, err := s.callerGrants(c, projectID)
	if err != nil {
		return err
	}
	if err := own.judge(give); err != nil {
		return s.refuseGrant(c, err)
	}
	release, err := s.guardEditors(c, func(st *staffing) { st.access.SetProjectRole(projectID, userID, req.RoleID) })
	if err != nil {
		return err
	}
	defer release()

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
	err = s.AuthStore.UpdateProjectMember(ctx, pm, own.judge)
	audit.done(err)
	if err != nil {
		return s.memberUnchanged(c, err)
	}
	// The stored membership also has the date it began.
	if stored, err := s.AuthStore.GetProjectMembership(ctx, projectID, userID); err == nil {
		pm = stored
	}
	return c.JSON(http.StatusOK, s.namedProjectMember(ctx, pm))
}

// HandleRemoveProjectMember removes a member from a project. Requires
// PermManageMembers, and the caller holds what the member had.
func (s *Server) HandleRemoveProjectMember(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	projectID := projectParam(c)
	userID := c.Param("uid")
	reach, err := s.callerGrantsIn(c)
	if err != nil {
		return err
	}
	own, err := reach.on(projectID)
	if err != nil {
		return permissionsUnavailable(c, err)
	}

	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventMemberRemoved,
		ProjectID:    projectID,
		ResourceType: "project_member",
		ResourceID:   userID,
		Data:         map[string]string{"scope": "project"},
	})
	err = s.AuthStore.RemoveProjectMember(ctx, projectID, userID, own.judge,
		s.standingWithin(c, &taking{caller: reach, projects: []string{projectID}}, userID))
	audit.done(err)
	if err != nil {
		return s.memberUnchanged(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// membershipGrant is what a membership request gives: the permissions of its
// role in its languages and region. An unknown role is a 400.
func (s *Server) membershipGrant(c *echo.Context, req ProjectMemberRequest, coords platauth.CoordinateFilter) (platauth.ResolvedPermission, error) {
	role, err := s.grantedRole(c, req.RoleID)
	if err != nil {
		return platauth.ResolvedPermission{}, err
	}
	return platauth.ResolvedPermission{
		Permissions: role.Permissions, Languages: req.Languages, Coordinates: platauth.CoordinateReach{coords},
	}, nil
}

// memberUnchanged answers a change to a membership that the store did not
// make: the member holds more than the caller, or would without it, the role
// was deleted, there is no such member, or the write failed.
func (s *Server) memberUnchanged(c *echo.Context, err error) error {
	if beyond, ok := errors.AsType[*standingBeyond](err); ok {
		return s.refuseStanding(c, beyond, "this membership")
	}
	if errors.Is(err, auth.ErrRoleGone) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid role_id"})
	}
	if _, ok := errors.AsType[*beyondCaller](err); ok {
		return s.refuseChange(c, "this member has permissions in the project that you do not have, so you cannot change or remove them")
	}
	return notFoundOr(c, err, "project member")
}
