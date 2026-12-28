package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

// All governance endpoints are workspace-scoped and restricted to admin/owner.

func (s *Server) govRequireAdmin(c *echo.Context) error {
	return s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner)
}

// requireProjectInWorkspace refuses a project id that names no project of the
// workspace, with the 404 the access middleware gives a project of another
// workspace, so the answer does not tell whether the project exists. A failed
// read is a 500. It returns errAnswered once it has written a response.
func (s *Server) requireProjectInWorkspace(c *echo.Context, projectID, wsID string) error {
	if s.ContentStore == nil {
		_ = c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "projects are not available"})
		return errAnswered
	}
	proj, err := s.ContentStore.GetProject(c.Request().Context(), projectID)
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && (proj == nil || proj.WorkspaceID != wsID):
		_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
		return errAnswered
	case err != nil:
		_ = serverErr(c, err)
		return errAnswered
	}
	return nil
}

// groupInWorkspace verifies the :gid group belongs to the request's workspace,
// preventing cross-workspace access via a known group ID (IDOR). It writes a
// 404 and returns a non-nil error on mismatch so the caller aborts.
func (s *Server) groupInWorkspace(c *echo.Context) error {
	wsID, _ := c.Get("workspace_id").(string)
	if _, err := s.AuthStore.GetGroup(c.Request().Context(), wsID, c.Param("gid")); err != nil {
		_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: "group not found"})
		return errAccessDenied
	}
	return nil
}

// sodRefusal is the sentence a caller sees when the workspace's
// separation-of-duties policy refuses their own work.
const sodRefusal = "separation of duties: you cannot review or approve your own work"

// movedOwnWorkRefusal is the sentence a caller sees when the policy refuses
// them a translation they wrote by hand in another file of the project, before
// a push brought the wording here.
const movedOwnWorkRefusal = "separation of duties: " + venue.RefusedMovedOwnWork

// selfReviewNotice is the sentence a caller sees when their approval of work
// they directed is recorded as a self-review: in a team under a warn or block
// policy, another member's approval decides it.
const selfReviewNotice = "recorded as your self-review of work you directed; another member approves it"

// eventTranslationSelfReview is the audit event of a self-review of a
// translation: a member's approval of work they directed.
const eventTranslationSelfReview = "review.self_review"

// recordSoDViolation logs an actor acting on their own work, under the policy
// that judged it. It is written whether the policy blocked or only warned: what
// is auditable is the conflict of interest, and warn exists to make it visible.
//
// targets is how many the record covers. A bulk pass over a corpus the caller
// wrote reports one record with the count rather than one per block, so the
// audit trail carries the fact rather than a flood of it.
func (s *Server) recordSoDViolation(c *echo.Context, actorID, resource string, mode platauth.SoDMode, targets int) {
	data := map[string]string{"actor": actorID, "resource": resource, "mode": string(mode)}
	if targets > 1 {
		data["targets"] = strconv.Itoa(targets)
	}
	s.emitAudit(c, auditEvent{
		Type:   platev.EventType("sod.violation"),
		Effect: "deny",
		Data:   data,
	})
}

// ── Groups ────────────────────────────────────────────────────────────────

type groupRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (s *Server) HandleListGroups(c *echo.Context) error {
	if err := s.requireWorkspacePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.AuthStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "auth not configured"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	groups, err := s.AuthStore.ListGroups(c.Request().Context(), wsID)
	if err != nil {
		return serverErr(c, err)
	}
	if groups == nil {
		groups = []*platauth.Group{}
	}
	return c.JSON(http.StatusOK, groups)
}

func (s *Server) HandleCreateGroup(c *echo.Context) error {
	if err := s.govRequireAdmin(c); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	var req groupRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Name == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name is required"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	g := &platauth.Group{WorkspaceID: wsID, Name: req.Name, Description: req.Description}
	if err := s.AuthStore.CreateGroup(c.Request().Context(), g); err != nil {
		return serverErr(c, err)
	}
	s.emitAudit(c, auditEvent{Type: platev.EventType("group.created"), ResourceType: "group", ResourceID: g.ID, Data: map[string]string{"name": g.Name}})
	return c.JSON(http.StatusCreated, g)
}

func (s *Server) HandleDeleteGroup(c *echo.Context) error {
	if err := s.govRequireAdmin(c); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	if err := s.groupInWorkspace(c); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	gid := c.Param("gid")
	own, err := s.requireGroupWithinCaller(c, gid, "")
	if err != nil {
		return err
	}
	members, err := s.AuthStore.ListGroupMembers(c.Request().Context(), gid)
	if err != nil {
		return serverErr(c, err)
	}
	// The team's deny rules go with it.
	release, err := s.guardEditors(c, func(st *staffing) {
		delete(st.access.Teams, gid)
		delete(st.access.TeamMembers, gid)
	})
	if err != nil {
		return err
	}
	defer release()
	if err := s.AuthStore.DeleteGroup(c.Request().Context(), wsID, gid, s.standingWithin(c, own, members...)); err != nil {
		return s.groupUnchanged(c, err, "this team", "group")
	}
	s.emitAudit(c, auditEvent{Type: platev.EventType("group.deleted"), ResourceType: "group", ResourceID: gid})
	return c.NoContent(http.StatusNoContent)
}

func (s *Server) HandleListGroupMembers(c *echo.Context) error {
	if err := s.requireWorkspacePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if err := s.groupInWorkspace(c); err != nil {
		return err
	}
	members, err := s.AuthStore.ListGroupMembers(c.Request().Context(), c.Param("gid"))
	if err != nil {
		return serverErr(c, err)
	}
	if members == nil {
		members = []string{}
	}
	return c.JSON(http.StatusOK, members)
}

func (s *Server) HandleAddGroupMember(c *echo.Context) error {
	if err := s.govRequireAdmin(c); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	if err := s.groupInWorkspace(c); err != nil {
		return err
	}
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := c.Bind(&req); err != nil || req.UserID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "user_id is required"})
	}
	gid := c.Param("gid")
	// A person added to a group gets what its bindings grant.
	if _, err := s.requireGroupWithinCaller(c, gid, ""); err != nil {
		return err
	}
	may, err := s.rolesWithinCaller(c)
	if err != nil {
		return err
	}
	release, err := s.guardEditors(c, func(st *staffing) { st.access.SetTeamMember(gid, req.UserID, true) })
	if err != nil {
		return err
	}
	defer release()
	switch err := s.AuthStore.AddGroupMember(c.Request().Context(), gid, req.UserID, may); {
	case errors.Is(err, auth.ErrOwnerOnly):
		return s.refuseOwnerOnly(c, "a deny rule binds this team, and only an owner can bind an owner to one")
	case errors.Is(err, auth.ErrRoleBeyond):
		return s.refuseChange(c, "a deny rule binds this team, and this member has workspace permissions that you do not have, so you cannot add them")
	case err != nil:
		return serverErr(c, err)
	}
	s.emitAudit(c, auditEvent{Type: platev.EventType("group.member_added"), ResourceType: "group", ResourceID: gid, Data: map[string]string{"user_id": req.UserID}})
	return c.NoContent(http.StatusNoContent)
}

func (s *Server) HandleRemoveGroupMember(c *echo.Context) error {
	if err := s.govRequireAdmin(c); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	if err := s.groupInWorkspace(c); err != nil {
		return err
	}
	gid := c.Param("gid")
	uid := c.Param("uid")
	own, err := s.requireGroupWithinCaller(c, gid, "")
	if err != nil {
		return err
	}
	// A deny rule of the team no longer binds the person.
	release, err := s.guardEditors(c, func(st *staffing) { st.access.SetTeamMember(gid, uid, false) })
	if err != nil {
		return err
	}
	defer release()
	if err := s.AuthStore.RemoveGroupMember(c.Request().Context(), gid, uid, s.standingWithin(c, own, uid)); err != nil {
		return s.groupUnchanged(c, err, "this team", "group member")
	}
	s.emitAudit(c, auditEvent{Type: platev.EventType("group.member_removed"), ResourceType: "group", ResourceID: gid, Data: map[string]string{"user_id": uid}})
	return c.NoContent(http.StatusNoContent)
}

type groupBindingRequest struct {
	ProjectID string   `json:"project_id"`
	RoleID    string   `json:"role_id"`
	Languages []string `json:"languages,omitempty"`
}

func (s *Server) HandleListGroupBindings(c *echo.Context) error {
	if err := s.requireWorkspacePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if err := s.groupInWorkspace(c); err != nil {
		return err
	}
	bindings, err := s.AuthStore.ListGroupRoleBindings(c.Request().Context(), c.Param("gid"))
	if err != nil {
		return serverErr(c, err)
	}
	if bindings == nil {
		bindings = []*platauth.GroupRoleBinding{}
	}
	return c.JSON(http.StatusOK, bindings)
}

func (s *Server) HandleAddGroupBinding(c *echo.Context) error {
	if err := s.govRequireAdmin(c); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	if err := s.groupInWorkspace(c); err != nil {
		return err
	}
	var req groupBindingRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.ProjectID == "" || req.RoleID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "project_id and role_id are required"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	// Verify the target project belongs to this workspace (prevents binding a
	// group to a project in another workspace).
	if s.ContentStore != nil {
		proj, err := s.ContentStore.GetProject(c.Request().Context(), req.ProjectID)
		if err != nil && !noSuch(err) {
			return serverErr(c, err)
		}
		if err != nil || proj.WorkspaceID != wsID {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "project not in this workspace"})
		}
	}
	tmpl, err := s.grantedRole(c, req.RoleID)
	if err != nil {
		return err
	}
	// Binding a role to a team grants it to every member of the team, so the
	// caller must hold it on the project as a membership requires.
	if err := s.requireGrantWithinCaller(c, req.ProjectID, platauth.ResolvedPermission{
		Permissions: tmpl.Permissions, Languages: req.Languages,
	}); err != nil {
		return err
	}
	b := &platauth.GroupRoleBinding{
		GroupID:     c.Param("gid"),
		WorkspaceID: wsID,
		ProjectID:   req.ProjectID,
		RoleID:      req.RoleID,
		Languages:   req.Languages,
	}
	release, err := s.guardEditors(c, func(st *staffing) {
		st.access.Grants = append(st.access.Grants, platauth.AccessGrant{ProjectID: b.ProjectID, RoleID: b.RoleID, TeamID: b.GroupID})
	})
	if err != nil {
		return err
	}
	defer release()
	if err := s.AuthStore.AddGroupRoleBinding(c.Request().Context(), b); errors.Is(err, auth.ErrRoleGone) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid role_id"})
	} else if err != nil {
		return serverErr(c, err)
	}
	s.emitAudit(c, auditEvent{Type: platev.EventType("group.binding_added"), ProjectID: req.ProjectID, ResourceType: "group_binding", ResourceID: b.ID, Data: map[string]string{"group_id": b.GroupID, "role_id": req.RoleID}})
	return c.JSON(http.StatusCreated, b)
}

func (s *Server) HandleRemoveGroupBinding(c *echo.Context) error {
	if err := s.govRequireAdmin(c); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	if err := s.groupInWorkspace(c); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	bid := c.Param("bid")
	own, err := s.requireGroupWithinCaller(c, c.Param("gid"), bid)
	if err != nil {
		return err
	}
	members, err := s.AuthStore.ListGroupMembers(c.Request().Context(), c.Param("gid"))
	if err != nil {
		return serverErr(c, err)
	}
	if err := s.AuthStore.RemoveGroupRoleBinding(c.Request().Context(), wsID, bid, s.standingWithin(c, own, members...)); err != nil {
		return s.groupUnchanged(c, err, "this role of the team", "role binding")
	}
	s.emitAudit(c, auditEvent{Type: platev.EventType("group.binding_removed"), ResourceType: "group_binding", ResourceID: bid})
	return c.NoContent(http.StatusNoContent)
}

// groupUnchanged answers a change to a group that the store did not make.
// without names what it would take from a member, and what the row it changes.
func (s *Server) groupUnchanged(c *echo.Context, err error, without, what string) error {
	if beyond, ok := errors.AsType[*standingBeyond](err); ok {
		return s.refuseStanding(c, beyond, without)
	}
	return notFoundOr(c, err, what)
}

// ── Deny rules ──────────────────────────────────────────────────────────────

type denyRuleRequest struct {
	SubjectType string   `json:"subject_type"` // user | role | group
	SubjectID   string   `json:"subject_id"`
	ProjectID   string   `json:"project_id,omitempty"` // empty = workspace-wide
	Permissions []string `json:"permissions"`
	Reason      string   `json:"reason,omitempty"`
}

func (s *Server) HandleListDenyRules(c *echo.Context) error {
	if err := s.requireLimits(c); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	rules, err := s.AuthStore.ListDenyRules(c.Request().Context(), wsID)
	if err != nil {
		return serverErr(c, err)
	}
	if rules == nil {
		rules = []*platauth.DenyRule{}
	}
	return c.JSON(http.StatusOK, rules)
}

func (s *Server) HandleCreateDenyRule(c *echo.Context) error {
	if err := s.govRequireAdmin(c); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	var req denyRuleRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	st := platauth.DenySubjectType(req.SubjectType)
	if st != platauth.DenySubjectUser && st != platauth.DenySubjectRole && st != platauth.DenySubjectGroup {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "subject_type must be user, role, or group"})
	}
	if req.SubjectID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "subject_id is required"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	if req.ProjectID != "" {
		if err := s.requireProjectInWorkspace(c, req.ProjectID, wsID); err != nil {
			return err
		}
	}
	denies, err := permissionsNamed(c, req.Permissions)
	if err != nil {
		return err
	}
	if denies == 0 {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "permissions is required: name what the rule takes away"})
	}
	r := &platauth.DenyRule{
		WorkspaceID: wsID,
		SubjectType: st,
		SubjectID:   req.SubjectID,
		ProjectID:   req.ProjectID,
		DeniedPerms: denies,
		Reason:      req.Reason,
	}
	may, err := s.rolesWithinCaller(c)
	if err != nil {
		return err
	}
	switch err := s.AuthStore.CreateDenyRule(c.Request().Context(), r, may); {
	case errors.Is(err, auth.ErrOwnerOnly):
		return s.refuseOwnerOnly(c, "only an owner can make a deny rule that binds an owner")
	case errors.Is(err, auth.ErrRoleBeyond):
		return s.refuseChange(c, "this rule binds somebody who has workspace permissions that you do not have, so you cannot make it")
	case err != nil:
		return serverErr(c, err)
	}
	s.emitAudit(c, auditEvent{
		Type: platev.EventType("deny_rule.created"), ProjectID: req.ProjectID,
		ResourceType: "deny_rule", ResourceID: r.ID,
		Data: map[string]string{"subject_type": req.SubjectType, "subject_id": req.SubjectID, "denied": r.DeniedPerms.String()},
	})
	return c.JSON(http.StatusCreated, r)
}

func (s *Server) HandleDeleteDenyRule(c *echo.Context) error {
	if err := s.requireLimits(c); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	rid := c.Param("rid")
	after, err := s.denyRuleStanding(c, wsID, rid)
	if err != nil {
		return err
	}
	release, err := s.guardEditors(c, func(st *staffing) {
		st.access.Denies = slices.DeleteFunc(st.access.Denies, func(r *platauth.DenyRule) bool { return r.ID == rid })
	})
	if err != nil {
		return err
	}
	defer release()
	err = s.AuthStore.DeleteDenyRule(c.Request().Context(), wsID, rid, after)
	if _, beyond := errors.AsType[*standingBeyond](err); beyond {
		return s.refuseChange(c, "without this rule somebody it binds has permissions that you do not have: ask a workspace owner")
	}
	if err != nil {
		return notFoundOr(c, err, "deny rule")
	}
	s.emitAudit(c, auditEvent{Type: platev.EventType("deny_rule.deleted"), ResourceType: "deny_rule", ResourceID: rid})
	return c.NoContent(http.StatusNoContent)
}

// requireLimits lets an owner or admin who manages members see and change what
// limits the workspace's people, its deny rules and what each role holds, and an
// owner whatever those say (actsAsOwner).
func (s *Server) requireLimits(c *echo.Context) error {
	if actsAsOwner(c) {
		return nil
	}
	if err := s.govRequireAdmin(c); err != nil {
		return err
	}
	return s.requireWorkspacePermission(c, platauth.PermManageMembers)
}

// denyRuleStanding judges what the people a deny rule binds hold once it is
// gone: the person, the members of the team or the holders of the role. It is
// nil for an owner (actsAsOwner). It returns errAnswered once it has written a
// response, a 404 for a rule the workspace does not have.
func (s *Server) denyRuleStanding(c *echo.Context, workspaceID, ruleID string) (auth.StandingJudge, error) {
	if actsAsOwner(c) {
		return nil, nil
	}
	rules, err := s.AuthStore.ListDenyRules(c.Request().Context(), workspaceID)
	if err != nil {
		return nil, serverErr(c, err)
	}
	i := slices.IndexFunc(rules, func(r *platauth.DenyRule) bool { return r.ID == ruleID })
	if i < 0 {
		_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: "deny rule not found"})
		return nil, errAnswered
	}
	rule := rules[i]
	reach, err := s.callerGrantsIn(c)
	if err != nil {
		return nil, err
	}
	t := &taking{caller: reach}
	t.from(rule)
	return s.standingWithinOf(c, t, func(ctx context.Context, after auth.AuthStore) ([]string, error) {
		switch rule.SubjectType {
		case platauth.DenySubjectGroup:
			return after.ListGroupMembers(ctx, rule.SubjectID)
		case platauth.DenySubjectRole:
			members, err := after.ListMembers(ctx, workspaceID)
			var ids []string
			for _, m := range members {
				if string(m.Role) == rule.SubjectID {
					ids = append(ids, m.UserID)
				}
			}
			return ids, err
		}
		return []string{rule.SubjectID}, nil
	}), nil
}

// ── Workspace role overrides ────────────────────────────────────────────────

func (s *Server) HandleListRoleOverrides(c *echo.Context) error {
	if err := s.requireLimits(c); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	overrides, err := s.AuthStore.ListWorkspaceRoleOverrides(c.Request().Context(), wsID)
	if err != nil {
		return serverErr(c, err)
	}
	out := map[string][]string{}
	for role, perms := range overrides {
		out[string(role)] = perms.Strings()
	}
	return c.JSON(http.StatusOK, out)
}

type roleOverrideRequest struct {
	Permissions []string `json:"permissions"`
}

func (s *Server) HandleSetRoleOverride(c *echo.Context) error {
	if err := s.requireLimits(c); err != nil {
		return err
	}
	role := platauth.Role(c.Param("role"))
	if !platauth.ValidRoles[role] {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid role"})
	}
	var req roleOverrideRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	perms, err := permissionsNamed(c, req.Permissions)
	if err != nil {
		return err
	}
	builtIn := len(req.Permissions) == 0
	if builtIn {
		perms = platauth.DefaultPermissionsForRole(role).Permissions
	}
	if !actsAsOwner(c) {
		may, err := s.rolesWithinCaller(c)
		if err != nil {
			return err
		}
		if err := s.requireRoleToChange(c, may, role); err != nil {
			return err
		}
		if err := s.requireGrantWithinCaller(c, "", platauth.ResolvedPermission{Permissions: perms}); err != nil {
			return err
		}
	}
	if role == platauth.RoleOwner && !perms.Has(platauth.PermManageMembers) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "the owner's role keeps manage_members, so that somebody can always manage this workspace"})
	}
	release, err := s.guardEditors(c, func(st *staffing) { st.access.Overrides[role] = perms })
	if err != nil {
		return err
	}
	defer release()
	if builtIn {
		err = s.AuthStore.ClearWorkspaceRoleOverride(c.Request().Context(), wsID, role)
	} else {
		err = s.AuthStore.SetWorkspaceRoleOverride(c.Request().Context(), wsID, role, perms)
	}
	if err != nil {
		return serverErr(c, err)
	}
	s.emitAudit(c, auditEvent{
		Type: platev.EventType("role_override.set"), ResourceType: "workspace_role", ResourceID: string(role),
		After: map[string]string{"permissions": perms.String()},
	})
	return c.JSON(http.StatusOK, map[string]any{"role": role, "permissions": perms.Strings()})
}

// ── Separation of duties ────────────────────────────────────────────────────

func (s *Server) HandleGetSoD(c *echo.Context) error {
	if err := s.requireWorkspacePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	mode, err := s.AuthStore.GetSoDMode(c.Request().Context(), wsID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"mode": string(mode)})
}

func (s *Server) HandleSetSoD(c *echo.Context) error {
	if err := s.govRequireAdmin(c); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	var req struct {
		Mode string `json:"mode"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	mode := platauth.SoDMode(req.Mode)
	if !platauth.ValidSoDModes[mode] {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "mode must be off, warn, or block"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	if err := s.AuthStore.SetSoDMode(c.Request().Context(), wsID, mode); err != nil {
		return serverErr(c, err)
	}
	s.emitAudit(c, auditEvent{Type: platev.EventType("sod.mode_changed"), ResourceType: "sod_policy", After: map[string]string{"mode": string(mode)}})
	return c.JSON(http.StatusOK, map[string]string{"mode": string(mode)})
}

// emitTranslationSelfReview records a member's approval of a translation they
// directed in the audit trail: one a peer decides, or, with decides set, one
// their approval decided as the workspace's only reviewer. mode is the policy
// the approval was judged under.
func (s *Server) emitTranslationSelfReview(c *echo.Context, proj *store.Project, blockID, locale string, mode platauth.SoDMode, decides bool) {
	actor, _ := c.Get("user_id").(string)
	s.emitAudit(c, auditEvent{
		Type:         platev.EventType(eventTranslationSelfReview),
		ProjectID:    proj.ID,
		ResourceType: "translation",
		ResourceID:   blockID + ":" + locale,
		Effect:       "allow",
		Data: map[string]string{
			"actor": actor, "block": blockID, "locale": locale, "mode": string(mode),
			"decides": strconv.FormatBool(decides),
		},
	})
}
