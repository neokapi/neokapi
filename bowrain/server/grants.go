package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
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
// workspace for an empty projectID, as the access middleware resolves it and
// with what the plan suspends (callerWorkspace): the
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
	reach, err := s.callerGrantsIn(c)
	if err != nil {
		return nil, err
	}
	own, err := reach.on(projectID)
	if err != nil {
		return nil, permissionsUnavailable(c, err)
	}
	return own, nil
}

// callerStands is callerGrants for every project of the workspace.
type callerStands struct {
	// on is what the caller holds on a project. It reads nothing.
	on func(projectID string) (*granter, error)
	// all reports that they hold everything on each of them.
	all bool
	// denied are the projects a deny rule takes something from them on.
	denied []string
}

// callerGrantsIn is callerGrants for every project of the workspace, in one set
// of reads.
func (s *Server) callerGrantsIn(c *echo.Context) (*callerStands, error) {
	workspace, err := s.callerWorkspace(c)
	if err != nil {
		return nil, err
	}
	ctx := c.Request().Context()
	role, _ := c.Get("workspace_role").(platauth.Role)
	at, err := s.principals().InWorkspace(ctx, requestPrincipal(c, principal.Request{
		UserID: workspace.UserID, WorkspaceID: workspace.WorkspaceID, Role: role, Stored: true,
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
	on := func(id string) (*granter, error) {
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
				return nil, err
			}
			if err == nil {
				g.held = append(g.held, platauth.ResolvedPermission{
					Permissions: p.Project, Languages: p.Languages, Coordinates: p.Coordinates,
				})
			}
		}
		return g, nil
	}
	own, err := on("")
	if err != nil {
		return nil, permissionsUnavailable(c, err)
	}
	return &callerStands{
		on: on, all: administers && len(denied) == 0 && own.holdsAll(), denied: slices.Collect(maps.Keys(denied)),
	}, nil
}

// roleBeyond refuses a change to a role template that gives, before or after
// it, what the caller does not hold.
type roleBeyond struct{ sentence string }

func (e *roleBeyond) Error() string { return e.sentence }

// judgeRole judges a change of what a role template gives. The caller holds in
// the workspace what it gives now and what it will give, and on each of the
// projects that use it as well. It returns a *roleBeyond, or a *beyondCaller for
// permissions that only the new ones hold.
func (r *callerStands) judgeRole(present, next platauth.Permission, projects []string) error {
	for _, id := range append([]string{""}, projects...) {
		own, err := r.on(id)
		if err != nil {
			return fmt.Errorf("resolve what the caller holds: %w", err)
		}
		if own.judge(platauth.ResolvedPermission{Permissions: present}) != nil {
			return &roleBeyond{"this role has permissions that you do not have, so you cannot change them"}
		}
		err = own.judge(platauth.ResolvedPermission{Permissions: next})
		if err != nil && id != "" {
			return &roleBeyond{"this role is used in a project where you hold less than that, so you cannot give it these permissions"}
		}
		if err != nil {
			return err
		}
	}
	return nil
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
		reason, sentence = "grant_beyond_region", "cannot grant access to a part of the content outside your own"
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

// taking is where a change takes something from people, a grant or a deny rule,
// and what the caller holds there.
type taking struct {
	caller *callerStands
	// projects are the projects it is taken on. everywhere is set for a deny
	// rule on the whole workspace: a person is then judged by their workspace
	// role, and on every project of the workspace where they were given
	// something or the caller is denied something.
	projects   []string
	everywhere bool
}

// from adds the projects a deny rule reaches.
func (t *taking) from(r *platauth.DenyRule) {
	if r.ProjectID == "" {
		t.everywhere = true
	} else {
		t.projects = append(t.projects, r.ProjectID)
	}
}

// of are the projects a person is judged on, "" for their workspace role.
func (t *taking) of(ctx context.Context, after auth.AuthStore, workspaceID, userID string) ([]string, error) {
	if !t.everywhere {
		return t.projects, nil
	}
	grants, err := after.ListProjectGrants(ctx, userID)
	if err != nil {
		return nil, err
	}
	on := slices.Concat([]string{""}, t.projects, t.caller.denied)
	for id, g := range grants {
		if g.WorkspaceID == workspaceID {
			on = append(on, id)
		}
	}
	slices.Sort(on)
	return slices.Compact(on), nil
}

// standingWithin judges what the people users have once something was taken from
// them (auth.StandingJudge). It is nil, which judges nothing, for a caller who
// holds everything in the workspace. A grant that is left and does not parse
// counts as everything.
func (s *Server) standingWithin(c *echo.Context, t *taking, users ...string) auth.StandingJudge {
	return s.standingWithinOf(c, t, func(context.Context, auth.AuthStore) ([]string, error) { return users, nil })
}

// standingWithinOf is standingWithin for people the store names once the change
// is made.
func (s *Server) standingWithinOf(c *echo.Context, t *taking, who func(ctx context.Context, after auth.AuthStore) ([]string, error)) auth.StandingJudge {
	if t.caller.all {
		return nil
	}
	workspaceID, _ := c.Get("workspace_id").(string)
	return func(ctx context.Context, after auth.AuthStore) error {
		users, err := who(ctx, after)
		if err != nil {
			return fmt.Errorf("read whom the change concerns: %w", err)
		}
		for _, user := range users {
			at, err := (&principal.Resolver{Store: after}).InWorkspace(ctx, principal.Request{UserID: user, WorkspaceID: workspaceID, Stored: true})
			if err != nil {
				return fmt.Errorf("resolve what is left: %w", err)
			}
			projects, err := t.of(ctx, after, workspaceID, user)
			if err != nil {
				return fmt.Errorf("resolve what is left: %w", err)
			}
			for _, id := range projects {
				own, err := t.caller.on(id)
				if err != nil {
					return fmt.Errorf("resolve what the caller holds: %w", err)
				}
				p, err := at(id)
				holds := platauth.ResolvedPermission{Permissions: p.Project, Languages: p.Languages, Coordinates: p.Coordinates}
				if _, damaged := errors.AsType[*platauth.ScopeUnreadableError](err); damaged {
					holds = platauth.ResolvedPermission{Permissions: platauth.PermAll}
				} else if errors.Is(err, principal.ErrNoMember) {
					continue
				} else if err != nil {
					return fmt.Errorf("resolve what is left: %w", err)
				}
				if own.judgeAlone(holds) != nil {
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
// have is a 404. It returns where the change takes something.
//
// A deny rule on the group takes something from its members, and ends for a
// person who leaves it, so what is left to the person counts there too.
func (s *Server) requireGroupWithinCaller(c *echo.Context, groupID, bindingID string) (*taking, error) {
	ctx := c.Request().Context()
	const refusal = "the team has permissions in one of its projects that you do not have, so you cannot change it"
	bindings, err := s.AuthStore.ListGroupRoleBindings(ctx, groupID)
	if _, damaged := errors.AsType[*platauth.ScopeUnreadableError](err); damaged {
		reach, err := s.callerGrantsIn(c)
		if err != nil {
			return nil, err
		}
		if !reach.all {
			return nil, s.refuseChange(c, refusal)
		}
		return &taking{caller: reach}, nil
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
	reach, err := s.callerGrantsIn(c)
	if err != nil {
		return nil, err
	}
	t := &taking{caller: reach}
	if bindingID == "" {
		workspaceID, _ := c.Get("workspace_id").(string)
		rules, err := s.AuthStore.ListDenyRules(ctx, workspaceID)
		if err != nil {
			return nil, serverErr(c, fmt.Errorf("read the deny rules: %w", err))
		}
		for _, r := range rules {
			if r.SubjectType == platauth.DenySubjectGroup && r.SubjectID == groupID {
				t.from(r)
			}
		}
	}
	for _, b := range bindings {
		t.projects = append(t.projects, b.ProjectID)
		own, err := reach.on(b.ProjectID)
		if err != nil {
			return nil, permissionsUnavailable(c, err)
		}
		role, err := s.AuthStore.GetRoleTemplate(ctx, b.WorkspaceID, b.RoleID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, serverErr(c, fmt.Errorf("read role %s: %w", b.RoleID, err))
		}
		if own.judge(platauth.ResolvedPermission{
			Permissions: role.Permissions, Languages: b.Languages, Coordinates: platauth.CoordinateReach{b.Coordinates},
		}) != nil {
			return nil, s.refuseChange(c, refusal)
		}
	}
	return t, nil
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
