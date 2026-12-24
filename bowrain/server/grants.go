package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// Whoever gives a person something on a project, changes what they were given
// or takes it away holds it there themselves: the permissions, the languages
// and the region. The rule is one for project memberships, the bindings of a
// group, role templates and the workspace's role overrides.

// granter is what the caller of a request may give on a project, or on the
// workspace for an empty project.
type granter struct {
	project string
	// held are the grants they hold themselves. What they give lies within one
	// of them whole.
	held []platauth.ResolvedPermission
}

// beyondCaller reports a grant that reaches beyond the caller's own. It is
// what granter.judge returns, inside a store's transaction or outside.
type beyondCaller struct {
	part platauth.GrantPart
	// missing are the permissions the caller does not hold, for
	// platauth.GrantPermissions.
	missing platauth.Permission
	// languages and region are what the caller may choose from instead. They
	// are empty for a grant that names neither, such as a role template.
	languages []string
	region    platauth.CoordinateReach
}

func (e *beyondCaller) Error() string {
	return "the grant reaches beyond the caller's own " + string(e.part)
}

// judge refuses a grant that lies within none of the caller's own.
func (g *granter) judge(give platauth.ResolvedPermission) error {
	beyond := &beyondCaller{part: platauth.GrantPermissions, missing: give.Permissions}
	for _, have := range g.held {
		part := give.Beyond(have)
		if part == platauth.GrantWithin {
			return nil
		}
		beyond = &beyondCaller{part: part, missing: give.Permissions &^ have.Permissions}
		if g.project != "" {
			beyond.languages, beyond.region = have.Languages, have.Coordinates
		}
	}
	return beyond
}

// callerGrants resolves what the caller holds on a project, or on the
// workspace for an empty projectID, as the access middleware resolves it: the
// project membership with the groups' bindings, or the workspace role with the
// workspace's override of it, minus the deny rules that reach the caller,
// narrowed by an API token's scopes.
//
// An owner or admin of the workspace also gives what they hold as such: a
// narrower membership of their own takes nothing from what they administer. A
// deny rule on the project still does.
//
// It returns errAnswered once it has written a response, a 503 for a read that
// failed among them.
func (s *Server) callerGrants(c *echo.Context, projectID string) (*granter, error) {
	own, err := s.callerGrantsOn(c, projectID)
	if err != nil {
		return nil, err
	}
	return own[projectID], nil
}

// callerGrantsOn is callerGrants for several projects, in one set of reads.
func (s *Server) callerGrantsOn(c *echo.Context, projectIDs ...string) (map[string]*granter, error) {
	workspace, err := s.callerWorkspace(c)
	if err != nil {
		return nil, err
	}
	ctx := c.Request().Context()
	role, _ := c.Get("workspace_role").(platauth.Role)
	plan, _ := c.Get("workspace_plan").(string)
	at, err := s.principals().InWorkspace(ctx, requestPrincipal(c, principal.Request{
		UserID: workspace.UserID, WorkspaceID: workspace.WorkspaceID, Role: role, Plan: plan,
	}))
	if principal.Unresolved(err) {
		return nil, permissionsUnavailable(c, err)
	}
	if err != nil {
		at = func(string) (principal.Principal, error) { return principal.Principal{}, principal.ErrNoMember }
	}
	administers := role == platauth.RoleOwner || role == platauth.RoleAdmin
	var denied map[string]platauth.Permission
	if administers {
		if denied, err = s.AuthStore.ListProjectDenies(ctx, workspace.WorkspaceID, workspace.UserID, role); err != nil {
			return nil, permissionsUnavailable(c, fmt.Errorf("read deny rules: %w", err))
		}
	}
	out := make(map[string]*granter, len(projectIDs))
	for _, id := range projectIDs {
		g := &granter{project: id}
		if id == "" || administers {
			g.held = append(g.held, platauth.ResolvedPermission{
				Permissions: workspace.Workspace &^ denied[id],
				Languages:   workspace.Languages, Coordinates: workspace.Coordinates,
			})
		}
		if id != "" {
			p, err := at(id)
			if principal.Unresolved(err) {
				return nil, permissionsUnavailable(c, err)
			}
			if err == nil {
				g.held = append(g.held, platauth.ResolvedPermission{
					Permissions: p.Project, Languages: p.Languages, Coordinates: p.Coordinates,
				})
			}
		}
		out[id] = g
	}
	return out, nil
}

// requireGrantWithinCaller refuses a grant on a project, or on the workspace
// for an empty projectID, that reaches beyond what the caller holds there. It
// returns errAnswered or errAccessDenied once it has written a response.
func (s *Server) requireGrantWithinCaller(c *echo.Context, projectID string, give platauth.ResolvedPermission) error {
	own, err := s.callerGrants(c, projectID)
	if err != nil {
		return err
	}
	if err := own.judge(give); err != nil {
		return s.refuseGrant(c, err)
	}
	return nil
}

// refuseGrant answers a grant beyond the caller's own (beyondCaller) with a
// 403 that says which part of it is, and records the denial.
func (s *Server) refuseGrant(c *echo.Context, err error) error {
	beyond, ok := errors.AsType[*beyondCaller](err)
	if !ok {
		return serverErr(c, err)
	}
	perm, reason, sentence := platauth.PermManageMembers, "", ""
	switch beyond.part {
	case platauth.GrantLanguages:
		reason, sentence = "grant_beyond_languages", "cannot grant languages beyond your own"
		if named := namedLanguages(beyond.languages); named != "" {
			sentence += ": choose from " + named
		}
	case platauth.GrantRegion:
		reason, sentence = "grant_outside_custody", "cannot grant custody outside your own"
		if named := namedRegions(beyond.region); named != "" {
			sentence += ": name a part of " + named
		}
	default:
		perm, reason, sentence = beyond.missing, "grant_beyond_own", "cannot grant permissions beyond your own"
	}
	s.emitAuthzDenied(c, perm, reason)
	return deny(c, sentence)
}

// refuseChange answers a change to what somebody else was given, when that is
// more than the caller holds, with a sentence that says whose it is.
func (s *Server) refuseChange(c *echo.Context, sentence string) error {
	s.emitAuthzDenied(c, platauth.PermManageMembers, "change_beyond_own")
	return deny(c, sentence)
}

// requireGroupWithinCaller refuses a change to a group that would give or take
// away more than the caller holds: every binding of the group, or the one
// named, is judged on its own project. A binding whose role is gone gives
// nothing. One whose scope does not parse is judged as everything, so whoever
// holds the whole workspace can take it away. A bindingID the group does not
// have is a 404.
func (s *Server) requireGroupWithinCaller(c *echo.Context, groupID, bindingID string) error {
	ctx := c.Request().Context()
	const refusal = "the group holds more than you do in one of its projects, so you cannot change it"
	bindings, err := s.AuthStore.ListGroupRoleBindings(ctx, groupID)
	if _, damaged := errors.AsType[*platauth.ScopeUnreadableError](err); damaged {
		own, err := s.callerGrants(c, "")
		if err != nil {
			return err
		}
		if own.judge(platauth.ResolvedPermission{Permissions: platauth.PermAll}) != nil {
			return s.refuseChange(c, refusal)
		}
		return nil
	}
	if err != nil {
		return serverErr(c, fmt.Errorf("read the group's bindings: %w", err))
	}
	if bindingID != "" {
		bindings = slices.DeleteFunc(bindings, func(b *platauth.GroupRoleBinding) bool { return b.ID != bindingID })
		if len(bindings) == 0 {
			_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: "role binding not found"})
			return errAnswered
		}
	}
	projects := make([]string, len(bindings))
	for i, b := range bindings {
		projects[i] = b.ProjectID
	}
	own, err := s.callerGrantsOn(c, projects...)
	if err != nil {
		return err
	}
	for _, b := range bindings {
		role, err := s.AuthStore.GetRoleTemplate(ctx, b.WorkspaceID, b.RoleID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return serverErr(c, fmt.Errorf("read role %s: %w", b.RoleID, err))
		}
		if own[b.ProjectID].judge(platauth.ResolvedPermission{
			Permissions: role.Permissions, Languages: b.Languages, Coordinates: platauth.CoordinateReach{b.Coordinates},
		}) != nil {
			return s.refuseChange(c, refusal)
		}
	}
	return nil
}

// namedLanguages and namedRegions name what the caller may choose from. They
// are empty when a token's scopes leave nothing.
func namedLanguages(languages []string) string {
	if len(languages) == 1 && languages[0] == principal.NoLanguage {
		return ""
	}
	return strings.Join(languages, ", ")
}

func namedRegions(reach platauth.CoordinateReach) string {
	names := make([]string, 0, len(reach))
	for _, region := range reach {
		if region.String() == principal.Nowhere[0].String() {
			return ""
		}
		names = append(names, region.String())
	}
	return strings.Join(names, " or ")
}

// grantedRole reads the role template a request gives somebody. An id that
// names no role of the workspace is a 400.
func (s *Server) grantedRole(c *echo.Context, roleID string) (*platauth.RoleTemplate, error) {
	workspaceID, _ := c.Get("workspace_id").(string)
	role, err := s.AuthStore.GetRoleTemplate(c.Request().Context(), workspaceID, roleID)
	if errors.Is(err, sql.ErrNoRows) {
		_ = c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid role_id"})
		return nil, errAnswered
	}
	if err != nil {
		return nil, serverErr(c, fmt.Errorf("read role %s: %w", roleID, err))
	}
	return role, nil
}
