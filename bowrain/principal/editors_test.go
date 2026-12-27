package principal_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// workspaceOfEditors is the fixture with an owner, a viewer, and more ways to
// have a role. The projects "p-a" and "p-b" are open and "p-old" is archived.
type workspaceOfEditors struct {
	*fixture
	roles map[string]string
}

var openProjects = []string{"p-a", "p-b"}

func newWorkspaceOfEditors(t *testing.T) *workspaceOfEditors {
	t.Helper()
	w := &workspaceOfEditors{fixture: newFixture(t), roles: map[string]string{}}
	templates, err := w.store.ListRoleTemplates(t.Context(), w.ws)
	require.NoError(t, err)
	for _, rt := range templates {
		w.roles[rt.Name] = rt.ID
	}
	w.person(t, "owner", platauth.RoleOwner)
	w.person(t, "viewer", platauth.RoleViewer)
	return w
}

func (w *workspaceOfEditors) person(t *testing.T, name string, role platauth.Role) string {
	t.Helper()
	u := &platauth.User{Email: name + "@example.com", Name: name}
	require.NoError(t, w.store.CreateUser(t.Context(), u))
	require.NoError(t, w.store.AddMember(t.Context(), w.ws, u.ID, role))
	w.users[name] = u.ID
	return u.ID
}

func (w *workspaceOfEditors) grant(t *testing.T, name, role string, m platauth.ProjectMembership) {
	t.Helper()
	m.UserID, m.RoleID, m.WorkspaceID = w.users[name], w.roles[role], w.ws
	require.NoError(t, w.store.AddProjectMember(t.Context(), &m))
}

func (w *workspaceOfEditors) role(t *testing.T, name, display string, perms platauth.Permission) {
	t.Helper()
	rt := &platauth.RoleTemplate{WorkspaceID: w.ws, Name: name, DisplayName: display, Permissions: perms}
	require.NoError(t, w.store.CreateRoleTemplate(t.Context(), rt))
	w.roles[name] = rt.ID
}

// editors returns the editors by name. It also asks the resolver of requests
// about each person on each project, which gives the same people.
func (w *workspaceOfEditors) editors(t *testing.T) map[string]principal.Editor {
	t.Helper()
	access, err := w.store.WorkspaceAccess(t.Context(), w.ws)
	require.NoError(t, err)
	list, err := principal.Editors(t.Context(), access, openProjects)
	require.NoError(t, err)

	byID := map[string]principal.Editor{}
	for _, e := range list {
		byID[e.UserID] = e
	}
	byName := map[string]principal.Editor{}
	for name, id := range w.users {
		if e, ok := byID[id]; ok {
			byName[name] = e
		}
		edits := false
		for _, project := range append([]string{""}, openProjects...) {
			p, err := w.r.Resolve(t.Context(), principal.Request{UserID: id, WorkspaceID: w.ws, ProjectID: project, Plan: "team"})
			require.False(t, principal.Unresolved(err))
			edits = edits || platauth.IsEditor(p.Project) || platauth.IsEditor(p.Workspace)
		}
		assert.Equal(t, edits, byName[name].UserID != "", "%s: a seat is for exactly the people who can edit", name)
	}
	assert.Len(t, byName, len(list))
	return byName
}

func names(editors map[string]principal.Editor) []string {
	var out []string
	for name := range editors {
		out = append(out, name)
	}
	return out
}

// The owner, the workspace's admins and the admins of a project are editors.
// Everybody else is free.
func TestEditors(t *testing.T) {
	w := newWorkspaceOfEditors(t)
	for _, role := range []string{"developer", "translator", "reviewer", "observer"} {
		w.person(t, role, platauth.RoleMember)
		w.grant(t, role, role, platauth.ProjectMembership{ProjectID: "p-a"})
	}

	editors := w.editors(t)

	assert.ElementsMatch(t, []string{"owner", "admin", "pm"}, names(editors))
	assert.Equal(t, platauth.RoleOwner, editors["owner"].Role)
	assert.Equal(t, platauth.RoleAdmin, editors["admin"].Role)
	assert.Equal(t, principal.Editor{UserID: w.users["pm"], Projects: []principal.EditorRole{{ProjectID: "p-a", Role: "Project Admin"}}}, editors["pm"])
}

// A role for one language or for one part of the content takes a seat too, and a
// person takes one seat for all of their roles.
func TestEditors_InAPart(t *testing.T) {
	w := newWorkspaceOfEditors(t)
	w.role(t, "terms", "Terms lead", platauth.PermViewContent|platauth.PermManageTerms)
	w.grant(t, "tr", "terms", platauth.ProjectMembership{ProjectID: "p-a", Languages: []string{"nb"}})
	w.grant(t, "tr", "terms", platauth.ProjectMembership{ProjectID: "p-b", Coordinates: platauth.CoordinateFilter{"brand": "acme"}})

	editors := w.editors(t)

	assert.ElementsMatch(t, []string{"owner", "admin", "pm", "tr"}, names(editors))
	assert.ElementsMatch(t, []principal.EditorRole{{ProjectID: "p-a", Role: "Terms lead"}, {ProjectID: "p-b", Role: "Terms lead"}}, editors["tr"].Projects)
}

func TestEditors_InATeam(t *testing.T) {
	w := newWorkspaceOfEditors(t)
	ctx := t.Context()
	team := &platauth.Group{WorkspaceID: w.ws, Name: "Brand"}
	require.NoError(t, w.store.CreateGroup(ctx, team))
	require.NoError(t, w.store.AddGroupMember(ctx, team.ID, w.users["tr"], platauth.WorkspaceRoles))
	assert.NotContains(t, w.editors(t), "tr", "a team without a role gives nothing")

	require.NoError(t, w.store.AddGroupRoleBinding(ctx, &platauth.GroupRoleBinding{
		GroupID: team.ID, WorkspaceID: w.ws, ProjectID: "p-b", RoleID: w.roles["project-admin"],
	}))
	assert.Equal(t, []principal.EditorRole{{ProjectID: "p-b", Role: "Project Admin", Team: "Brand"}}, w.editors(t)["tr"].Projects)
}

// A role on an archived project takes no seat.
func TestEditors_OnAnArchivedProject(t *testing.T) {
	w := newWorkspaceOfEditors(t)
	w.grant(t, "tr", "project-admin", platauth.ProjectMembership{ProjectID: "p-old"})
	assert.NotContains(t, w.editors(t), "tr")
}

// What the workspace adds to a role or takes from a person counts.
func TestEditors_ChangedRolesAndDenyRules(t *testing.T) {
	w := newWorkspaceOfEditors(t)
	ctx := t.Context()
	require.NoError(t, w.store.SetWorkspaceRoleOverride(ctx, w.ws, platauth.RoleMember, translator|platauth.PermManageVoice))
	assert.Equal(t, platauth.RoleMember, w.editors(t)["tr"].Role)
	require.NoError(t, w.store.SetWorkspaceRoleOverride(ctx, w.ws, platauth.RoleMember, translator))
	assert.NotContains(t, w.editors(t), "tr")

	deny := func(rule platauth.DenyRule) {
		rule.WorkspaceID = w.ws
		require.NoError(t, w.store.CreateDenyRule(ctx, &rule, nil))
	}
	deny(platauth.DenyRule{SubjectType: platauth.DenySubjectUser, SubjectID: w.users["pm"], ProjectID: "p-a", DeniedPerms: platauth.PermManageVoice})
	assert.Contains(t, w.editors(t), "pm", "the terms are left")
	deny(platauth.DenyRule{SubjectType: platauth.DenySubjectUser, SubjectID: w.users["pm"], ProjectID: "p-a", DeniedPerms: platauth.PermManageTerms})
	assert.NotContains(t, w.editors(t), "pm")
	deny(platauth.DenyRule{SubjectType: platauth.DenySubjectRole, SubjectID: string(platauth.RoleAdmin), DeniedPerms: platauth.PermManageVoice | platauth.PermManageTerms})
	assert.NotContains(t, w.editors(t), "admin")
}

// The owner takes a seat in every case.
func TestEditors_TheOwnerIsAlwaysOne(t *testing.T) {
	w := newWorkspaceOfEditors(t)
	require.NoError(t, w.store.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: w.ws, SubjectType: platauth.DenySubjectRole, SubjectID: string(platauth.RoleOwner), DeniedPerms: platauth.PermManageVoice | platauth.PermManageTerms,
	}, nil))
	access, err := w.store.WorkspaceAccess(t.Context(), w.ws)
	require.NoError(t, err)
	list, err := principal.Editors(t.Context(), access, nil)
	require.NoError(t, err)
	assert.Contains(t, list, principal.Editor{UserID: w.users["owner"], Role: platauth.RoleOwner})
}

// A machine token takes no seat, and somebody without a membership has no
// permission, whatever is left in a project.
func TestEditors_OnlyMembers(t *testing.T) {
	w := newWorkspaceOfEditors(t)
	ctx := t.Context()
	require.NoError(t, w.store.CreateAPIToken(ctx, &platauth.APIToken{UserID: w.users["admin"], WorkspaceID: w.ws, Name: "ci", Scopes: `["*"]`}, "hash-ci"))
	before := w.editors(t)
	require.NoError(t, w.store.RemoveMember(ctx, w.ws, w.users["pm"], platauth.WorkspaceRoles))
	after := w.editors(t)
	assert.ElementsMatch(t, []string{"owner", "admin", "pm"}, names(before))
	assert.ElementsMatch(t, []string{"owner", "admin"}, names(after))
}

// On Free, only the owner changes the voice and the terms. What the others were
// given stays stored, is reported as suspended, and works again on Team.
func TestResolve_OnFreeOnlyTheOwnerEdits(t *testing.T) {
	w := newWorkspaceOfEditors(t)
	edits := platauth.PermManageVoice | platauth.PermManageTerms
	at := func(name, project, plan string) principal.Principal {
		return w.resolve(t, principal.Request{UserID: w.users[name], ProjectID: project, Plan: plan})
	}
	for _, who := range []struct{ name, project string }{{"admin", "p-b"}, {"pm", "p-a"}} {
		free := at(who.name, who.project, "free")
		assert.False(t, platauth.IsEditor(free.Project), who.name)
		assert.Equal(t, edits, free.Suspended, who.name)
		team := at(who.name, who.project, "team")
		assert.True(t, team.Project.Has(edits), who.name)
		assert.Zero(t, team.Suspended, who.name)
		assert.Equal(t, team.Project&^edits, free.Project, "%s keeps everything else", who.name)
	}
	owner := at("owner", "p-a", "free")
	assert.True(t, owner.Project.Has(edits))
	assert.Zero(t, owner.Suspended)
	assert.Zero(t, at("tr", "p-a", "free").Suspended, "nothing is suspended for somebody who was given nothing")

	stored := w.resolve(t, principal.Request{UserID: w.users["admin"], Plan: "free", Stored: true})
	assert.True(t, stored.Workspace.Has(edits), "the stored permissions are without the plan")
}

// EditorRoles agrees with Editors about a person who has only the role.
func TestEditorRoles(t *testing.T) {
	w := newWorkspaceOfEditors(t)
	roles := func() []platauth.Role {
		access, err := w.store.WorkspaceAccess(t.Context(), w.ws)
		require.NoError(t, err)
		got, err := principal.EditorRoles(t.Context(), access)
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, []platauth.Role{platauth.RoleOwner, platauth.RoleAdmin}, roles())

	require.NoError(t, w.store.SetWorkspaceRoleOverride(t.Context(), w.ws, platauth.RoleMember, platauth.PermViewContent|platauth.PermManageTerms))
	require.NoError(t, w.store.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: w.ws, SubjectType: platauth.DenySubjectRole, SubjectID: string(platauth.RoleAdmin),
		DeniedPerms: platauth.PermManageVoice | platauth.PermManageTerms,
	}, nil))
	assert.Equal(t, []platauth.Role{platauth.RoleOwner, platauth.RoleMember}, roles())
	assert.Equal(t, platauth.RoleMember, w.editors(t)["tr"].Role)
}
