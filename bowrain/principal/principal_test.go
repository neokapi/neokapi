package principal_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// fixture is a workspace on a real auth store with a translator ("tr"), a
// translator who administers project "p-a" ("pm"), and a workspace admin.
type fixture struct {
	store *auth.PostgresAuthStore
	r     *principal.Resolver
	ws    string
	users map[string]string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	store, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	ws := &platauth.Workspace{Name: "Harbour", Slug: "harbour"}
	require.NoError(t, store.CreateWorkspace(ctx, ws))
	require.NoError(t, store.SeedDefaultRoleTemplates(ctx, ws.ID))
	f := &fixture{store: store, ws: ws.ID, users: map[string]string{}}
	for name, role := range map[string]platauth.Role{"tr": platauth.RoleMember, "pm": platauth.RoleMember, "admin": platauth.RoleAdmin} {
		u := &platauth.User{Email: name + "@example.com", Name: name}
		require.NoError(t, store.CreateUser(ctx, u))
		require.NoError(t, store.AddMember(ctx, ws.ID, u.ID, role))
		f.users[name] = u.ID
	}
	templates, err := store.ListRoleTemplates(ctx, ws.ID)
	require.NoError(t, err)
	var adminRole string
	for _, rt := range templates {
		if rt.Name == "project-admin" {
			adminRole = rt.ID
		}
	}
	require.NotEmpty(t, adminRole)
	require.NoError(t, store.AddProjectMember(ctx, &platauth.ProjectMembership{
		ProjectID: "p-a", UserID: f.users["pm"], RoleID: adminRole, WorkspaceID: ws.ID,
	}))
	f.r = &principal.Resolver{Store: store}
	return f
}

func (f *fixture) resolve(t *testing.T, req principal.Request) principal.Principal {
	t.Helper()
	if req.WorkspaceID == "" {
		req.WorkspaceID = f.ws
	}
	p, err := f.r.Resolve(t.Context(), req)
	require.NoError(t, err)
	return p
}

var translator = platauth.DefaultPermissionsForRole(platauth.RoleMember).Permissions

func TestResolve_ProjectMembershipAndWorkspaceRole(t *testing.T) {
	f := newFixture(t)
	pm := f.resolve(t, principal.Request{UserID: f.users["pm"], ProjectID: "p-a"})
	assert.Equal(t, principal.Person, pm.Kind)
	assert.True(t, pm.Project.Has(platauth.PermManageTerms), "the project membership decides on its project")
	assert.Equal(t, translator, pm.Workspace, "the workspace role decides in the workspace")
	assert.Equal(t, pm.Project, pm.At("p-a"))
	assert.Equal(t, translator, pm.At(""))
	assert.Equal(t, pm.Project&pm.Workspace, pm.At("p-b"), "another project is judged no wider than the workspace role")
	assert.False(t, pm.Landing([]string{"p-a", "p-b"}).Has(platauth.PermManageTerms), "a write landing in both needs the permission in both")

	tr := f.resolve(t, principal.Request{UserID: f.users["tr"], ProjectID: "p-a"})
	assert.Equal(t, translator, tr.Project)
}

func TestResolve_OverrideAndDenies(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	require.NoError(t, f.store.SetWorkspaceRoleOverride(ctx, f.ws, platauth.RoleMember, translator|platauth.PermManageTerms))
	tr := f.resolve(t, principal.Request{UserID: f.users["tr"], ProjectID: "p-a"})
	assert.True(t, tr.Project.Has(platauth.PermManageTerms), "the workspace's override of the role applies on a project")
	assert.True(t, tr.Workspace.Has(platauth.PermManageTerms), "and in the workspace")

	require.NoError(t, f.store.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: f.ws, SubjectType: platauth.DenySubjectUser, SubjectID: f.users["tr"], DeniedPerms: platauth.PermManageTerms,
	}, nil))
	tr = f.resolve(t, principal.Request{UserID: f.users["tr"], ProjectID: "p-a"})
	assert.False(t, tr.Project.Has(platauth.PermManageTerms), "a deny rule wins over the override")
	assert.False(t, tr.Workspace.Has(platauth.PermManageTerms))
}

func TestResolve_TokenScopes(t *testing.T) {
	f := newFixture(t)
	admin := f.resolve(t, principal.Request{UserID: f.users["admin"], ProjectID: "p-a", TokenID: "t1", Scopes: `["translate:fr"]`, ScopesRead: true})
	assert.Equal(t, platauth.PermViewContent|platauth.PermTranslate, admin.Project)
	assert.Equal(t, platauth.PermViewContent|platauth.PermTranslate, admin.Workspace, "the scope narrows the workspace answer too")
	assert.Equal(t, []string{"fr"}, admin.Languages)

	_, err := f.r.Resolve(t.Context(), principal.Request{UserID: f.users["admin"], WorkspaceID: f.ws, TokenID: "t1", Scopes: `{"translate"`, ScopesRead: true})
	require.ErrorIs(t, err, principal.ErrUnreadableScope, "an unreadable scope never resolves to the role")
}

// A scope bound to a project grants on that project only: neither in the
// workspace nor on another project.
func TestResolve_ProjectBoundTokenScopes(t *testing.T) {
	f := newFixture(t)
	read := platauth.PermViewContent
	tr := platauth.PermViewContent | platauth.PermTranslate
	manage := platauth.PermAll &^ (platauth.PermManageProject | platauth.PermManageMembers)
	tok := func(projectID, scopes string) principal.Principal {
		return f.resolve(t, principal.Request{UserID: f.users["admin"], ProjectID: projectID, TokenID: "t1", Scopes: scopes, ScopesRead: true})
	}

	onA := tok("p-a", `["project:p-a:translate:fr"]`)
	assert.Equal(t, tr, onA.Project)
	assert.Equal(t, []string{"fr"}, onA.Languages)
	assert.Zero(t, onA.Workspace, "a project-bound scope grants nothing in the workspace")
	assert.Zero(t, onA.At("p-b"), "nor on another project")

	onB, err := f.r.Resolve(t.Context(), principal.Request{UserID: f.users["admin"], WorkspaceID: f.ws, ProjectID: "p-b", TokenID: "t1", Scopes: `["project:p-a:translate"]`, ScopesRead: true})
	require.ErrorIs(t, err, principal.ErrNoMember, "a token with no scope for p-b has no standing there")
	assert.Zero(t, onB.Project)
	assert.Zero(t, onB.Workspace)
	assert.Zero(t, tok("", `["project:p-a:admin"]`).Workspace, "nor in the workspace")

	mixed := tok("p-a", `["project:p-a:manage","read"]`)
	assert.Equal(t, manage, mixed.Project)
	assert.Equal(t, read, mixed.Workspace, "the workspace takes the unbound scope alone")
	assert.Equal(t, read, mixed.At("p-b"))
	assert.Equal(t, read, tok("p-b", `["project:p-a:manage","read"]`).Project)

	full := tok("p-a", `["project:p-a:*"]`)
	assert.True(t, full.Project.Has(platauth.PermManageTerms), "project:p-a:* is full access on p-a")
	assert.Zero(t, full.Workspace, "and nothing in the workspace")
	_, err = f.r.Resolve(t.Context(), principal.Request{UserID: f.users["admin"], WorkspaceID: f.ws, ProjectID: "p-b", TokenID: "t1", Scopes: `["project:p-a:*"]`, ScopesRead: true})
	require.ErrorIs(t, err, principal.ErrNoMember, "or on another project")
}

func TestResolve_StoredTokenScopesForAPusher(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	tok := &platauth.APIToken{UserID: f.users["admin"], WorkspaceID: f.ws, Name: "narrow", Scopes: `["translate"]`}
	require.NoError(t, f.store.CreateAPIToken(ctx, tok, "hash-narrow"))

	perm, err := f.r.ProjectPermissions(f.ws)(ctx, "p-a", platstore.Pusher{UserID: f.users["admin"], TokenID: tok.ID})
	require.NoError(t, err)
	assert.False(t, perm.Has(platauth.PermManageTerms), "a write stamped with a narrowed token is judged by its scopes")

	perm, err = f.r.ProjectPermissions(f.ws)(ctx, "p-a", platstore.Pusher{UserID: f.users["admin"]})
	require.NoError(t, err)
	assert.True(t, perm.Has(platauth.PermManageTerms))

	bad := &platauth.APIToken{UserID: f.users["admin"], WorkspaceID: f.ws, Name: "bad", Scopes: `{"x"`}
	require.NoError(t, f.store.CreateAPIToken(ctx, bad, "hash-bad"))
	_, err = f.r.ProjectPermissions(f.ws)(ctx, "p-a", platstore.Pusher{UserID: f.users["admin"], TokenID: bad.ID})
	require.ErrorIs(t, err, principal.ErrUnreadableScope)
}

func TestResolve_ToolNeverReviews(t *testing.T) {
	f := newFixture(t)
	tool := f.resolve(t, principal.Request{UserID: f.users["admin"], ProjectID: "p-a", Tool: "ci", TokenID: "t2"})
	assert.Equal(t, principal.Tool, tool.Kind)
	assert.False(t, tool.Project.Has(platauth.PermReview))
	assert.False(t, tool.Workspace.Has(platauth.PermReview))
	assert.True(t, tool.Project.Has(platauth.PermManageTerms))
}

func TestResolve_NoMember(t *testing.T) {
	f := newFixture(t)
	p, err := f.r.Resolve(t.Context(), principal.Request{UserID: "stranger", WorkspaceID: f.ws, ProjectID: "p-a"})
	require.ErrorIs(t, err, principal.ErrNoMember)
	assert.Zero(t, p.Project)
	assert.Zero(t, p.Workspace)
}

// The principal a context carries answers for its own writes, so a worker
// judges a push by the principal the server resolved for it.
func TestProjectPermissions_CarriedPrincipal(t *testing.T) {
	f := newFixture(t)
	carried := principal.Principal{Kind: principal.Person, UserID: f.users["tr"], ProjectID: "p-a", Project: platauth.PermAll}
	ctx := principal.WithContext(t.Context(), carried)
	perm, err := f.r.ProjectPermissions(f.ws)(ctx, "p-a", carried.Pusher())
	require.NoError(t, err)
	assert.Equal(t, platauth.PermAll, perm)

	perm, err = f.r.ProjectPermissions(f.ws)(ctx, "p-a", platstore.Pusher{UserID: f.users["pm"]})
	require.NoError(t, err)
	assert.True(t, perm.Has(platauth.PermManageTerms), "another stamp is resolved, not answered from the carried principal")
}

// A claim token brings its project's content and governs nothing: it holds no
// permission that manages terms, voice profiles, content memory, the project
// or its members, and none anywhere but the project it claims. Its stamp
// names the claim; the system's stamp is the server's mark.
func TestClaimAndSystemPrincipals(t *testing.T) {
	c := principal.ClaimOf("p-1")
	assert.Equal(t, principal.Claim, c.Kind)
	assert.Empty(t, c.UserID)
	for _, perm := range []platauth.Permission{
		platauth.PermManageTerms, platauth.PermManageVoice, platauth.PermManageMemory,
		platauth.PermManageProject, platauth.PermManageMembers, platauth.PermReview,
		platauth.PermManageConnectors, platauth.PermManageAutomation,
	} {
		assert.False(t, c.At("p-1").Has(perm), "a claim holds no %v", perm)
	}
	assert.True(t, c.At("p-1").Has(platauth.PermManageFiles), "a claim brings the project's content")
	assert.Zero(t, c.At(""), "a claim holds nothing on the workspace")
	assert.Zero(t, c.At("p-2"), "a claim holds nothing on another project")
	assert.Equal(t, platstore.Pusher{Claim: "p-1"}, c.Pusher())

	s := principal.SystemOf("p-1")
	assert.Equal(t, principal.System, s.Kind)
	assert.Zero(t, s.At("p-1"), "the system holds no permission")
	assert.Equal(t, platstore.ServerPusher(), s.Pusher())
}

// failingGrants is a store one of whose reads fails.
type failingGrants struct {
	principal.Store
	project, override, denies, membership, plan error
}

func (s failingGrants) ResolveProjectPermissions(ctx context.Context, projectID, userID string) (*platauth.ResolvedPermission, error) {
	if s.project != nil {
		return nil, s.project
	}
	return s.Store.ResolveProjectPermissions(ctx, projectID, userID)
}

func (s failingGrants) ListProjectGrants(ctx context.Context, userID string) (map[string]platauth.ProjectGrant, error) {
	if s.project != nil {
		return nil, s.project
	}
	return s.Store.ListProjectGrants(ctx, userID)
}

func (s failingGrants) ListProjectDenies(ctx context.Context, workspaceID, userID string, role platauth.Role) (map[string]platauth.Permission, error) {
	if s.denies != nil {
		return nil, s.denies
	}
	return s.Store.ListProjectDenies(ctx, workspaceID, userID, role)
}

func (s failingGrants) GetWorkspaceRoleOverride(ctx context.Context, workspaceID string, role platauth.Role) (platauth.Permission, bool, error) {
	if s.override != nil {
		return 0, false, s.override
	}
	return s.Store.GetWorkspaceRoleOverride(ctx, workspaceID, role)
}

func (s failingGrants) ResolveDenies(ctx context.Context, workspaceID, projectID, userID string, role platauth.Role) (platauth.Permission, error) {
	if s.denies != nil {
		return 0, s.denies
	}
	return s.Store.ResolveDenies(ctx, workspaceID, projectID, userID, role)
}

func (s failingGrants) GetMembership(ctx context.Context, workspaceID, userID string) (*platauth.Membership, error) {
	if s.membership != nil {
		return nil, s.membership
	}
	return s.Store.GetMembership(ctx, workspaceID, userID)
}

func (s failingGrants) GetWorkspace(ctx context.Context, id string) (*platauth.Workspace, error) {
	if s.plan != nil {
		return nil, s.plan
	}
	return s.Store.GetWorkspace(ctx, id)
}

// A grant that cannot be read leaves no permissions: the workspace role does
// not stand in for it.
func TestResolve_AnUnreadableGrantGrantsNothing(t *testing.T) {
	f := newFixture(t)
	down := errors.New("the database is down")
	req := principal.Request{UserID: f.users["admin"], WorkspaceID: f.ws, ProjectID: "p-a"}
	require.NotZero(t, f.resolve(t, req).Project, "an admin with no project grant has the role's permissions")

	for name, store := range map[string]failingGrants{
		"project grant": {Store: f.store, project: down},
		"role override": {Store: f.store, override: down},
		"deny rules":    {Store: f.store, denies: down},
		"membership":    {Store: f.store, membership: down},
		"plan":          {Store: f.store, plan: down},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := (&principal.Resolver{Store: store}).Resolve(t.Context(), req)
			require.ErrorIs(t, err, down)
			assert.True(t, principal.Unresolved(err))
			assert.Zero(t, p.Project)
			assert.Zero(t, p.Workspace)

			_, err = (&principal.Resolver{Store: store}).InWorkspace(t.Context(), req)
			require.ErrorIs(t, err, down)
			assert.True(t, principal.Unresolved(err))
		})
	}
}

// InWorkspace answers for each project of a workspace as Resolve does.
func TestInWorkspace_AnswersAsResolve(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	roles, err := f.store.ListRoleTemplates(ctx, f.ws)
	require.NoError(t, err)
	role := map[string]string{}
	for _, r := range roles {
		role[r.Name] = r.ID
	}
	// The translator reaches p-b through two groups, one language each, and
	// has a direct membership of p-c, which a rule denies.
	for _, lang := range []string{"fr", "de"} {
		g := &platauth.Group{WorkspaceID: f.ws, Name: lang}
		require.NoError(t, f.store.CreateGroup(ctx, g))
		require.NoError(t, f.store.AddGroupMember(ctx, g.ID, f.users["tr"], nil))
		require.NoError(t, f.store.AddGroupRoleBinding(ctx, &platauth.GroupRoleBinding{
			WorkspaceID: f.ws, GroupID: g.ID, ProjectID: "p-b", RoleID: role["translator"], Languages: []string{lang},
		}))
	}
	require.NoError(t, f.store.AddProjectMember(ctx, &platauth.ProjectMembership{
		ProjectID: "p-c", UserID: f.users["tr"], RoleID: role["project-admin"], WorkspaceID: f.ws,
	}))
	require.NoError(t, f.store.SetWorkspaceRoleOverride(ctx, f.ws, platauth.RoleMember, translator|platauth.PermManageTerms))
	for _, d := range []platauth.DenyRule{
		{SubjectType: platauth.DenySubjectUser, SubjectID: f.users["tr"], ProjectID: "p-c", DeniedPerms: platauth.PermViewContent},
		{SubjectType: platauth.DenySubjectRole, SubjectID: string(platauth.RoleMember), DeniedPerms: platauth.PermManageFiles},
	} {
		d.WorkspaceID = f.ws
		require.NoError(t, f.store.CreateDenyRule(ctx, &d, nil))
	}

	for _, req := range []principal.Request{
		{},
		{Role: platauth.RoleMember, Plan: "free"},
		{TokenID: "t1", ScopesRead: true, Scopes: `["project:p-b:translate:fr"]`, TokenWorkspace: f.ws},
		{TokenID: "t1", ScopesRead: true, Scopes: `["read"]`, TokenWorkspace: f.ws, Tool: "agent"},
	} {
		for _, user := range []string{"tr", "pm", "admin"} {
			req.UserID, req.WorkspaceID = f.users[user], f.ws
			at, err := f.r.InWorkspace(ctx, req)
			require.NoError(t, err)
			for _, project := range []string{"p-a", "p-b", "p-c", "p-d"} {
				req.ProjectID = project
				want, wantErr := f.r.Resolve(ctx, req)
				got, gotErr := at(project)
				assert.Equal(t, wantErr, gotErr, "%s on %s", user, project)
				assert.Equal(t, want, got, "%s on %s", user, project)
			}
		}
	}

	_, err = f.r.InWorkspace(ctx, principal.Request{UserID: f.users["admin"], WorkspaceID: f.ws, TokenID: "t1", Scopes: `{"translate"`, ScopesRead: true})
	require.ErrorIs(t, err, principal.ErrUnreadableScope)

	at, err := f.r.InWorkspace(ctx, principal.Request{UserID: f.users["tr"], WorkspaceID: f.ws})
	require.NoError(t, err)
	require.NoError(t, f.store.Close(), "what it returns reads nothing")
	b, err := at("p-b")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"fr", "de"}, b.Languages)
	c, err := at("p-c")
	require.NoError(t, err)
	assert.False(t, c.Project.Has(platauth.PermViewContent), "a rule for one project counts there")
	assert.True(t, b.Project.Has(platauth.PermViewContent), "and on no other")
}

// Finding nothing is an answer: it refuses and is not a failed read.
func TestUnresolved_LeavesAnswersAlone(t *testing.T) {
	f := newFixture(t)
	_, err := f.r.Resolve(t.Context(), principal.Request{UserID: "nobody", WorkspaceID: f.ws, ProjectID: "p-a"})
	require.ErrorIs(t, err, principal.ErrNoMember)
	assert.False(t, principal.Unresolved(err))
	assert.False(t, principal.Unresolved(principal.ErrUnreadableScope))
	assert.False(t, principal.Unresolved(nil))
}

// A token works only in the workspace it was minted in: given by the caller
// or read from the token's record, another workspace is ErrNoMember. A
// deleted token narrows nothing, as before.
func TestResolve_TokenWorksOnlyInItsWorkspace(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	other := &platauth.Workspace{Name: "Quay", Slug: "quay"}
	require.NoError(t, f.store.CreateWorkspace(ctx, other))
	require.NoError(t, f.store.AddMember(ctx, other.ID, f.users["admin"], platauth.RoleAdmin))

	read := principal.Request{UserID: f.users["admin"], TokenID: "t1", Scopes: `["*"]`, ScopesRead: true, TokenWorkspace: f.ws}
	read.WorkspaceID = f.ws
	_, err := f.r.Resolve(ctx, read)
	require.NoError(t, err)
	read.WorkspaceID = other.ID
	p, err := f.r.Resolve(ctx, read)
	require.ErrorIs(t, err, principal.ErrNoMember)
	assert.Zero(t, p.Workspace)

	tok := &platauth.APIToken{UserID: f.users["admin"], WorkspaceID: f.ws, Name: "home", Scopes: `["*"]`}
	require.NoError(t, f.store.CreateAPIToken(ctx, tok, "hash-home"))
	_, err = f.r.Resolve(ctx, principal.Request{UserID: f.users["admin"], WorkspaceID: f.ws, TokenID: tok.ID})
	require.NoError(t, err)
	_, err = f.r.Resolve(ctx, principal.Request{UserID: f.users["admin"], WorkspaceID: other.ID, TokenID: tok.ID})
	require.ErrorIs(t, err, principal.ErrNoMember, "the token's record names its workspace")

	require.NoError(t, f.store.DeleteAPIToken(ctx, tok.ID))
	_, err = f.r.Resolve(ctx, principal.Request{UserID: f.users["admin"], WorkspaceID: other.ID, TokenID: tok.ID})
	require.NoError(t, err, "a deleted token narrows nothing it stamped")
}
