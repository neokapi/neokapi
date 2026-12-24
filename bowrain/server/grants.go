package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// Whoever gives a person something on a project, changes what they were given
// or takes it away holds it there themselves: the permissions, the languages
// and the region. What the person has afterwards counts as given: without a
// membership or a group they have their workspace role on the project. The rule
// is one for project memberships, a group's members and bindings, workspace
// roles, role templates and the workspace's role overrides.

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
	return g.judgeBy(give, platauth.ResolvedPermission.Beyond)
}

// judgeAlone is judge for everything a person holds on the project.
func (g *granter) judgeAlone(holds platauth.ResolvedPermission) error {
	return g.judgeBy(holds, platauth.ResolvedPermission.BeyondAlone)
}

// holdsAll reports that nothing anybody holds reaches beyond the caller.
func (g *granter) holdsAll() bool {
	return g.judge(platauth.ResolvedPermission{Permissions: platauth.PermAll}) == nil
}

func (g *granter) judgeBy(give platauth.ResolvedPermission, within func(give, have platauth.ResolvedPermission) platauth.GrantPart) error {
	beyond := &beyondCaller{part: platauth.GrantPermissions, missing: give.Permissions}
	for _, have := range g.held {
		part := within(give, have)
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

// standingBeyond reports a change that leaves somebody with more on a project
// than the caller holds there. byGroup says that a group gives it to them, and
// not their workspace role.
type standingBeyond struct{ byGroup bool }

func (e *standingBeyond) Error() string {
	return "what the person has afterwards reaches beyond the caller's own"
}

// standingWithin judges what the people users have on the projects of own once
// something was taken from them (auth.StandingJudge). It is nil, which judges
// nothing, for a caller who holds everything there. A grant that is left and
// does not parse counts as everything.
func (s *Server) standingWithin(c *echo.Context, own map[string]*granter, users ...string) auth.StandingJudge {
	projects := make([]string, 0, len(own))
	for id, g := range own {
		if !g.holdsAll() {
			projects = append(projects, id)
		}
	}
	if len(projects) == 0 {
		return nil
	}
	workspaceID, _ := c.Get("workspace_id").(string)
	return func(ctx context.Context, after auth.AuthStore) error {
		for _, user := range users {
			at, err := (&principal.Resolver{Store: after}).InWorkspace(ctx, principal.Request{UserID: user, WorkspaceID: workspaceID})
			if err != nil {
				return fmt.Errorf("resolve what is left: %w", err)
			}
			for _, id := range projects {
				p, err := at(id)
				holds := platauth.ResolvedPermission{Permissions: p.Project, Languages: p.Languages, Coordinates: p.Coordinates}
				if _, damaged := errors.AsType[*platauth.ScopeUnreadableError](err); damaged {
					holds = platauth.ResolvedPermission{Permissions: platauth.PermAll}
				} else if errors.Is(err, principal.ErrNoMember) {
					continue
				} else if err != nil {
					return fmt.Errorf("resolve what is left: %w", err)
				}
				if own[id].judgeAlone(holds) != nil {
					_, err := after.ResolveProjectPermissions(ctx, id, user)
					return &standingBeyond{byGroup: !errors.Is(err, sql.ErrNoRows)}
				}
			}
		}
		return nil
	}
}

// refuseStanding answers a change that standingWithin refused. without names
// what the change takes away.
func (s *Server) refuseStanding(c *echo.Context, err *standingBeyond, without string) error {
	has := "their workspace role"
	if err.byGroup {
		has = "the role of a team"
	}
	return s.refuseChange(c, "without "+without+" the person has "+has+", which allows more here than you hold: ask a workspace admin")
}

// requireGroupWithinCaller refuses a change to a group that would give or take
// away more than the caller holds: every binding of the group, or the one
// named, is judged on its own project. A binding whose role is gone gives
// nothing. One whose scope does not parse is judged as everything, so whoever
// holds the whole workspace can take it away. A bindingID the group does not
// have is a 404. It returns what the caller holds on those projects.
//
// A deny rule on the group takes something from its members, and ends for a
// person who leaves it. Its projects are among those returned, "" for a rule on
// the whole workspace, so that what is left to the person is judged there too.
func (s *Server) requireGroupWithinCaller(c *echo.Context, groupID, bindingID string) (map[string]*granter, error) {
	ctx := c.Request().Context()
	const refusal = "the team holds more than you do in one of its projects, so you cannot change it"
	bindings, err := s.AuthStore.ListGroupRoleBindings(ctx, groupID)
	if _, damaged := errors.AsType[*platauth.ScopeUnreadableError](err); damaged {
		own, err := s.callerGrants(c, "")
		if err != nil {
			return nil, err
		}
		if own.judge(platauth.ResolvedPermission{Permissions: platauth.PermAll}) != nil {
			return nil, s.refuseChange(c, refusal)
		}
		return nil, nil
	}
	if err != nil {
		return nil, serverErr(c, fmt.Errorf("read the group's bindings: %w", err))
	}
	if bindingID != "" {
		bindings = slices.DeleteFunc(bindings, func(b *platauth.GroupRoleBinding) bool { return b.ID != bindingID })
		if len(bindings) == 0 {
			_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: "role binding not found"})
			return nil, errAnswered
		}
	}
	projects := make([]string, len(bindings))
	for i, b := range bindings {
		projects[i] = b.ProjectID
	}
	if bindingID == "" {
		workspaceID, _ := c.Get("workspace_id").(string)
		rules, err := s.AuthStore.ListDenyRules(ctx, workspaceID)
		if err != nil {
			return nil, serverErr(c, fmt.Errorf("read the deny rules: %w", err))
		}
		for _, r := range rules {
			if r.SubjectType == platauth.DenySubjectGroup && r.SubjectID == groupID {
				projects = append(projects, r.ProjectID)
			}
		}
	}
	own, err := s.callerGrantsOn(c, projects...)
	if err != nil {
		return nil, err
	}
	for _, b := range bindings {
		role, err := s.AuthStore.GetRoleTemplate(ctx, b.WorkspaceID, b.RoleID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, serverErr(c, fmt.Errorf("read role %s: %w", b.RoleID, err))
		}
		if own[b.ProjectID].judge(platauth.ResolvedPermission{
			Permissions: role.Permissions, Languages: b.Languages, Coordinates: platauth.CoordinateReach{b.Coordinates},
		}) != nil {
			return nil, s.refuseChange(c, refusal)
		}
	}
	return own, nil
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
