package server

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// grantWorkspace is a policy workspace with one project and people who manage
// its members with different standing.
type grantWorkspace struct {
	*policyWorkspace
	project string
	roles   map[string]string // name → id
	bearer  map[string]string // person → JWT
}

// standing is what a person of a grantWorkspace holds on the project.
type standing struct {
	person, role string
	languages    []string
	region       platauth.CoordinateFilter
	// workspace is their role in the workspace, a member's when it is empty.
	workspace platauth.Role
}

func newGrantWorkspace(t *testing.T) *grantWorkspace {
	t.Helper()
	pw := newPolicyWorkspace(t)
	ctx := t.Context()
	proj := &platstore.Project{Name: "Docs", WorkspaceID: pw.wsID, DefaultSourceLanguage: "en"}
	require.NoError(t, pw.srv.ContentStore.CreateProject(ctx, proj))
	g := &grantWorkspace{policyWorkspace: pw, project: proj.ID, roles: map[string]string{}, bearer: map[string]string{
		"owner": pw.byRole[platauth.RoleOwner], "admin": pw.byRole[platauth.RoleAdmin],
	}}
	templates, err := pw.srv.AuthStore.ListRoleTemplates(ctx, pw.wsID)
	require.NoError(t, err)
	for _, rt := range templates {
		g.roles[rt.Name] = rt.ID
	}
	const lead = platauth.PermViewContent | platauth.PermTranslate | platauth.PermManageMembers
	for name, perms := range map[string]platauth.Permission{
		"people": platauth.PermViewContent | platauth.PermManageMembers,
		"lead":   lead,
		"terms":  lead | platauth.PermManageTerms,
	} {
		rt := &platauth.RoleTemplate{ID: "role-" + name, WorkspaceID: pw.wsID, Name: name, DisplayName: name, Permissions: perms}
		require.NoError(t, pw.srv.AuthStore.CreateRoleTemplate(ctx, rt))
		g.roles[name] = rt.ID
	}
	for _, at := range []standing{
		{person: "manager", role: "people"},
		{person: "lead", role: "lead"},
		{person: "norwegian", role: "lead", languages: []string{"nb", "nn"}},
		{person: "acme", role: "terms", region: platauth.CoordinateFilter{"brand": "acme"}},
		{person: "creator", role: "project-admin"},
	} {
		g.join(t, at)
	}
	return g
}

// join adds a member of the workspace and gives them at on the project.
func (g *grantWorkspace) join(t *testing.T, at standing) {
	t.Helper()
	ctx := t.Context()
	u := &platauth.User{ID: "u-" + at.person, Email: at.person + "@example.com", Name: at.person}
	require.NoError(t, g.srv.AuthStore.CreateUser(ctx, u))
	require.NoError(t, g.srv.AuthStore.AddMember(ctx, g.wsID, u.ID, cmp.Or(at.workspace, platauth.RoleMember)))
	if at.role != "" {
		g.put(t, u.ID, at)
	}
	tok, err := platauth.GenerateToken(u, "test-secret", time.Hour)
	require.NoError(t, err)
	g.bearer[at.person] = tok
}

// put stores a membership as it is, judged by nobody.
func (g *grantWorkspace) put(t *testing.T, userID string, at standing) {
	t.Helper()
	require.NoError(t, g.srv.AuthStore.AddProjectMember(t.Context(), &platauth.ProjectMembership{
		ProjectID: g.project, UserID: userID, RoleID: g.roles[at.role], WorkspaceID: g.wsID,
		Languages: at.languages, Coordinates: at.region,
	}))
}

// tokenOf mints an API token of a person.
func (g *grantWorkspace) tokenOf(t *testing.T, userID, scopes string) string {
	t.Helper()
	seed := sha256.Sum256([]byte(userID + scopes))
	plaintext := "bwt_" + hex.EncodeToString(seed[:])
	hash := sha256.Sum256([]byte(plaintext))
	require.NoError(t, g.srv.AuthStore.CreateAPIToken(t.Context(), &platauth.APIToken{
		UserID: userID, WorkspaceID: g.wsID, Name: "t", TokenPrefix: plaintext[:8], Scopes: scopes,
	}, hex.EncodeToString(hash[:])))
	return plaintext
}

// membership is a member's stored role, languages and region, empty for a
// person who is none.
func (g *grantWorkspace) membership(t *testing.T, userID string) string {
	t.Helper()
	m, err := g.srv.AuthStore.GetProjectMembership(t.Context(), g.project, userID)
	if err != nil {
		return ""
	}
	raw, err := json.Marshal([]any{m.RoleID, m.Languages, m.Coordinates})
	require.NoError(t, err)
	return string(raw)
}

const (
	noPermissions = "cannot grant permissions beyond your own"
	noLanguages   = "cannot grant languages beyond your own"
	noRegion      = "cannot grant access to a part of the content outside your own"
	holdsMore     = "this member has permissions in the project that you do not have"
	leftWithMore  = "without this membership the person has their workspace role, which allows more here than you hold"
)

// Whoever adds, changes or removes a member of a project holds in that project
// what they give and what they take away: the permissions, the languages and
// the region. A refusal changes nothing.
func TestProjectMembers_StayWithinWhatTheCallerHolds(t *testing.T) {
	acme, support := platauth.CoordinateFilter{"brand": "acme"}, platauth.CoordinateFilter{"brand": "acme", "channel": "support"}
	other := platauth.CoordinateFilter{"brand": "other"}
	nb := []string{"nb"}

	for _, tc := range []struct {
		name string
		by   string // who asks
		// scopes makes them ask with a token of theirs.
		scopes string
		method string
		// member is who it is about, already a member as had unless it is empty.
		member string
		had    standing
		give   standing
		// refused is the start of the sentence, empty for a change that is made.
		refused string
	}{
		// Permissions.
		{name: "a role within the caller's", by: "lead", method: http.MethodPost, member: "sam", give: standing{role: "translator"}},
		{name: "a role beyond the caller's", by: "manager", method: http.MethodPost, member: "sam", give: standing{role: "translator"}, refused: noPermissions},
		{name: "the strongest role", by: "lead", method: http.MethodPost, member: "sam", give: standing{role: "project-admin"}, refused: noPermissions},
		{name: "a member changed to a role within", by: "lead", method: http.MethodPut, member: "sam", had: standing{role: "observer"}, give: standing{role: "translator"}},
		{name: "a member changed to a role beyond", by: "lead", method: http.MethodPut, member: "sam", had: standing{role: "observer"}, give: standing{role: "reviewer"}, refused: noPermissions},

		// The person themselves.
		{name: "one's own role lowered", by: "manager", method: http.MethodPut, member: "manager", give: standing{role: "observer"}},
		{name: "one's own role raised", by: "manager", method: http.MethodPut, member: "manager", give: standing{role: "project-admin"}, refused: noPermissions},
		{name: "one's own languages opened", by: "norwegian", method: http.MethodPut, member: "norwegian", give: standing{role: "lead"}, refused: noLanguages},
		{name: "one's own languages narrowed", by: "norwegian", method: http.MethodPut, member: "norwegian", give: standing{role: "lead", languages: nb}},
		{name: "one's own region removed", by: "acme", method: http.MethodPut, member: "acme", give: standing{role: "terms"}, refused: noRegion},
		{name: "one's own region narrowed", by: "acme", method: http.MethodPut, member: "acme", give: standing{role: "terms", region: support}},
		{name: "one's own membership given up for a workspace role that allows more", by: "manager", method: http.MethodDelete, member: "manager", refused: leftWithMore},
		{name: "one's own membership given up for a workspace role within", by: "sam", method: http.MethodDelete, member: "sam", had: standing{role: "people", workspace: platauth.RoleViewer}},

		// Languages.
		{name: "one of the caller's languages", by: "norwegian", method: http.MethodPost, member: "sam", give: standing{role: "translator", languages: nb}},
		{name: "a language of somebody else's", by: "norwegian", method: http.MethodPost, member: "sam", give: standing{role: "translator", languages: []string{"nb", "fr"}}, refused: noLanguages + ": choose from nb, nn"},
		{name: "every language", by: "norwegian", method: http.MethodPost, member: "sam", give: standing{role: "translator"}, refused: noLanguages},

		// The region. An empty one is the whole space, whatever the role is.
		{name: "the caller's region", by: "acme", method: http.MethodPost, member: "sam", give: standing{role: "terms", region: acme}},
		{name: "a part of the caller's region", by: "acme", method: http.MethodPost, member: "sam", give: standing{role: "terms", region: support}},
		{name: "another region", by: "acme", method: http.MethodPost, member: "sam", give: standing{role: "terms", region: other}, refused: noRegion + ": name a part of brand=acme"},
		{name: "the whole space", by: "acme", method: http.MethodPost, member: "sam", give: standing{role: "terms"}, refused: noRegion},
		{name: "the whole space for a role no region narrows", by: "acme", method: http.MethodPost, member: "sam", give: standing{role: "translator"}, refused: noRegion},

		// What the member has.
		{name: "a member who holds more lowered", by: "lead", method: http.MethodPut, member: "sam", had: standing{role: "reviewer"}, give: standing{role: "observer"}, refused: holdsMore},
		{name: "a member who holds more removed", by: "lead", method: http.MethodDelete, member: "sam", had: standing{role: "reviewer"}, refused: holdsMore},
		{name: "a member who holds as much removed", by: "lead", method: http.MethodDelete, member: "sam", had: standing{role: "translator", workspace: platauth.RoleViewer}},
		{name: "a member with other languages removed", by: "norwegian", method: http.MethodDelete, member: "sam", had: standing{role: "translator", languages: []string{"fr"}}, refused: holdsMore},
		{name: "a member with the caller's language removed", by: "norwegian", method: http.MethodDelete, member: "sam", had: standing{role: "translator", languages: nb, workspace: platauth.RoleViewer}},
		{name: "a member of another region removed", by: "acme", method: http.MethodDelete, member: "sam", had: standing{role: "terms", region: other}, refused: holdsMore},
		{name: "a member of the caller's region removed", by: "acme", method: http.MethodDelete, member: "sam", had: standing{role: "terms", region: support, workspace: platauth.RoleViewer}},

		// What the member has afterwards: their workspace role.
		{name: "a member left with a workspace role that allows more", by: "lead", method: http.MethodDelete, member: "sam", had: standing{role: "observer"}, refused: leftWithMore},
		{name: "a member left with a workspace role that allows as much", by: "creator", method: http.MethodDelete, member: "sam", had: standing{role: "observer"}},
		{name: "that member lowered instead", by: "lead", method: http.MethodPut, member: "sam", had: standing{role: "translator"}, give: standing{role: "observer"}},
		{name: "a member left with every language", by: "owner", scopes: `["admin:nb"]`, method: http.MethodDelete, member: "sam", had: standing{role: "observer", languages: nb}, refused: leftWithMore},
		{name: "a member left to view, which no language narrows", by: "owner", scopes: `["admin:nb"]`, method: http.MethodDelete, member: "sam", had: standing{role: "observer", languages: nb, workspace: platauth.RoleViewer}},

		// Tokens carry what their scopes leave of the person's own.
		{name: "a full token of the owner", by: "owner", scopes: `["*"]`, method: http.MethodPost, member: "sam", give: standing{role: "project-admin"}},
		{name: "a token of the owner limited to a language", by: "owner", scopes: `["admin:nb"]`, method: http.MethodPost, member: "sam", give: standing{role: "reviewer"}, refused: noLanguages + ": choose from nb"},
		{name: "that token in its language", by: "owner", scopes: `["admin:nb"]`, method: http.MethodPost, member: "sam", give: standing{role: "reviewer", languages: nb}},
		{name: "a token of the owner limited to a region", by: "owner", scopes: `["admin@brand=acme"]`, method: http.MethodPut, member: "sam", had: standing{role: "observer", region: acme}, give: standing{role: "terms"}, refused: noRegion},
		{name: "that token in its region", by: "owner", scopes: `["admin@brand=acme"]`, method: http.MethodPut, member: "sam", had: standing{role: "observer", region: acme}, give: standing{role: "terms", region: acme}},
		{name: "a full token of a lead", by: "lead", scopes: `["*"]`, method: http.MethodPost, member: "sam", give: standing{role: "reviewer"}, refused: noPermissions},

		// Those who administer the workspace, and the person who created the
		// project.
		{name: "an owner gives everything", by: "owner", method: http.MethodPost, member: "sam", give: standing{role: "project-admin"}},
		{name: "an admin gives everything", by: "admin", method: http.MethodPost, member: "sam", give: standing{role: "project-admin"}},
		{name: "an admin removes a project admin", by: "admin", method: http.MethodDelete, member: "sam", had: standing{role: "project-admin"}},
		{name: "the creator gives everything", by: "creator", method: http.MethodPost, member: "sam", give: standing{role: "project-admin"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGrantWorkspace(t)
			userID := "u-" + tc.member
			if g.bearer[tc.member] == "" {
				tc.had.person = tc.member
				g.join(t, tc.had)
			}
			bearer := g.bearer[tc.by]
			if tc.scopes != "" {
				issuer := "u-" + tc.by
				if tc.by == "owner" {
					issuer = g.ownerID
				}
				bearer = g.tokenOf(t, issuer, tc.scopes)
			}
			path := "/api/v1/" + g.slug + "/" + g.project + "/members"
			made := http.StatusCreated
			var body string
			if tc.method != http.MethodDelete {
				raw, err := json.Marshal(ProjectMemberRequest{
					UserID: userID, RoleID: g.roles[tc.give.role], Languages: tc.give.languages, Coordinates: tc.give.region,
				})
				require.NoError(t, err)
				body = string(raw)
			}
			if tc.method != http.MethodPost {
				path, made = path+"/"+userID, http.StatusOK
			}
			if tc.method == http.MethodDelete {
				made = http.StatusNoContent
			}
			before := g.membership(t, userID)

			rec := g.do(t, tc.method, path, bearer, body)

			if tc.refused != "" {
				require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				var answer ErrorResponse
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
				assert.Contains(t, answer.Error, tc.refused)
				assert.Equal(t, before, g.membership(t, userID), "nothing is stored")
				return
			}
			require.Equal(t, made, rec.Code, rec.Body.String())
			if tc.method == http.MethodDelete {
				assert.Empty(t, g.membership(t, userID))
				return
			}
			m, err := g.srv.AuthStore.GetProjectMembership(t.Context(), g.project, userID)
			require.NoError(t, err)
			assert.Equal(t, g.roles[tc.give.role], m.RoleID)
			assert.ElementsMatch(t, tc.give.languages, m.Languages)
			assert.Equal(t, tc.give.region.String(), m.Coordinates.String())
		})
	}
}

// A membership is of a project that exists. The id of none is not found, and
// nothing is stored under it.
func TestProjectMembers_OfAProjectThatExists(t *testing.T) {
	g := newGrantWorkspace(t)
	body := fmt.Sprintf(`{"user_id":"u-sam","role_id":%q}`, g.roles["translator"])
	for _, project := range []string{"no-such-project", ""} {
		rec := g.do(t, http.MethodPost, "/api/v1/"+g.slug+"/"+project+"/members", g.bearer["owner"], body)
		assert.Equal(t, http.StatusNotFound, rec.Code, "%q: %s", project, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "project not found")
		members, err := g.srv.AuthStore.ListProjectMembers(t.Context(), project)
		require.NoError(t, err)
		assert.Empty(t, members, "%q", project)
	}
}

// A membership always has a role: a change that names none, or one the
// workspace does not have, is refused and changes nothing.
func TestProjectMembers_AChangeNamesARole(t *testing.T) {
	g := newGrantWorkspace(t)
	g.join(t, standing{person: "sam", role: "observer"})
	before := g.membership(t, "u-sam")
	for body, want := range map[string]string{
		`{"languages":["nb"]}`:                "role_id is required",
		`{"role_id":"","languages":["nb"]}`:   "role_id is required",
		`{"role_id":"gone","languages":null}`: "invalid role_id",
	} {
		rec := g.do(t, http.MethodPut, "/api/v1/"+g.slug+"/"+g.project+"/members/u-sam", g.bearer["owner"], body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		assert.JSONEq(t, `{"error":"`+want+`"}`, rec.Body.String())
		assert.Equal(t, before, g.membership(t, "u-sam"))
	}
}

// An owner whose own membership is narrower still gives what the workspace role
// holds, except what a deny rule takes from them on the project.
func TestProjectMembers_TheStandingOfAnAdmin(t *testing.T) {
	g := newGrantWorkspace(t)
	g.put(t, "user-admin", standing{role: "people", languages: []string{"nb"}})
	g.join(t, standing{person: "sam"})
	g.join(t, standing{person: "kim"})
	members := "/api/v1/" + g.slug + "/" + g.project + "/members"
	add := func(person, role string) int {
		return g.do(t, http.MethodPost, members, g.bearer["admin"], `{"user_id":"u-`+person+`","role_id":"`+g.roles[role]+`"}`).Code
	}

	assert.Equal(t, http.StatusCreated, add("sam", "terms"))
	require.NoError(t, g.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: g.wsID, ProjectID: g.project, SubjectType: platauth.DenySubjectUser, SubjectID: "user-admin",
		DeniedPerms: platauth.PermManageTerms,
	}, nil))
	assert.Equal(t, http.StatusForbidden, add("kim", "terms"), "a deny rule on the project counts")
	assert.Equal(t, http.StatusCreated, add("kim", "lead"))
}

// What a member of a project has once the membership is gone is what the
// server resolves for them then: a workspace role as the workspace set it, or
// the groups that stay.
func TestProjectMembers_WhatIsLeftIsWhatTheServerResolves(t *testing.T) {
	remove := func(t *testing.T, g *grantWorkspace, by string) (int, string) {
		t.Helper()
		rec := g.do(t, http.MethodDelete, "/api/v1/"+g.slug+"/"+g.project+"/members/u-sam", g.bearer[by], "")
		return rec.Code, rec.Body.String()
	}

	t.Run("an override of the workspace role counts", func(t *testing.T) {
		g := newGrantWorkspace(t)
		g.join(t, standing{person: "sam", role: "observer"})
		require.NoError(t, g.srv.AuthStore.SetWorkspaceRoleOverride(t.Context(), g.wsID, platauth.RoleMember, platauth.PermViewContent))
		code, body := remove(t, g, "lead")
		assert.Equal(t, http.StatusNoContent, code, body)
	})

	t.Run("a deny rule on the person counts", func(t *testing.T) {
		g := newGrantWorkspace(t)
		g.join(t, standing{person: "sam", role: "observer"})
		require.NoError(t, g.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
			WorkspaceID: g.wsID, ProjectID: g.project, SubjectType: platauth.DenySubjectUser, SubjectID: "u-sam",
			DeniedPerms: platauth.PermManageFiles | platauth.PermRunFlows,
		}, nil))
		code, body := remove(t, g, "lead")
		assert.Equal(t, http.StatusNoContent, code, body)
	})

	t.Run("a group that stays decides", func(t *testing.T) {
		for role, refused := range map[string]bool{"terms": true, "observer": false} {
			g := newGrantWorkspace(t)
			ctx := t.Context()
			g.join(t, standing{person: "sam", role: "observer"})
			group := &platauth.Group{WorkspaceID: g.wsID, Name: "team"}
			require.NoError(t, g.srv.AuthStore.CreateGroup(ctx, group))
			require.NoError(t, g.srv.AuthStore.AddGroupMember(ctx, group.ID, "u-sam", nil))
			require.NoError(t, g.srv.AuthStore.AddGroupRoleBinding(ctx, &platauth.GroupRoleBinding{
				GroupID: group.ID, WorkspaceID: g.wsID, ProjectID: g.project, RoleID: g.roles[role],
			}))
			code, body := remove(t, g, "lead")
			if refused {
				assert.Equal(t, http.StatusForbidden, code, body)
				assert.Contains(t, body, "without this membership the person has the role of a team, which allows more here than you hold")
				assert.NotEmpty(t, g.membership(t, "u-sam"))
				continue
			}
			assert.Equal(t, http.StatusNoContent, code, body)
		}
	})
}

// A group gives its members what its bindings grant, so whoever changes the
// group or its bindings holds that on each project.
func TestGroups_StayWithinWhatTheCallerHolds(t *testing.T) {
	g := newGrantWorkspace(t)
	ctx := t.Context()
	groups := "/api/v1/" + g.slug + "/groups"
	owner, admin := g.bearer["owner"], g.bearer["admin"]
	group := func(name, role string) (id, binding string) {
		t.Helper()
		rec := g.do(t, http.MethodPost, groups, owner, `{"name":"`+name+`"}`)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var made struct{ ID string }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &made))
		id = made.ID
		rec = g.do(t, http.MethodPost, groups+"/"+id+"/bindings", owner, `{"project_id":"`+g.project+`","role_id":"`+g.roles[role]+`"}`)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &made))
		return id, made.ID
	}
	strong, strongBinding := group("terms", "terms")
	plain, plainBinding := group("readers", "observer")
	require.NoError(t, g.srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: g.wsID, ProjectID: g.project, SubjectType: platauth.DenySubjectUser, SubjectID: "user-admin",
		DeniedPerms: platauth.PermManageTerms,
	}, nil))

	for _, tc := range []struct{ name, method, path, body string }{
		{"a person added", http.MethodPost, "/members", `{"user_id":"u-lead"}`},
		{"a person removed", http.MethodDelete, "/members/u-lead", ""},
		{"the binding removed", http.MethodDelete, "/bindings/", ""},
		{"the group deleted", http.MethodDelete, "", ""},
	} {
		at := func(id, binding string) string {
			path := groups + "/" + id + tc.path
			if tc.path == "/bindings/" {
				path += binding
			}
			return path
		}
		rec := g.do(t, tc.method, at(strong, strongBinding), admin, tc.body)
		assert.Equal(t, http.StatusForbidden, rec.Code, tc.name)
		assert.Contains(t, rec.Body.String(), "the team has permissions in one of its projects that you do not have", tc.name)
		rec = g.do(t, tc.method, at(plain, plainBinding), admin, tc.body)
		assert.Equal(t, http.StatusNoContent, rec.Code, "%s: %s", tc.name, rec.Body.String())
	}
	bindings, err := g.srv.AuthStore.ListGroupRoleBindings(ctx, strong)
	require.NoError(t, err)
	assert.Len(t, bindings, 1, "the refused changes left the group as it was")

	// A group limited to a language, by a token limited to another.
	rec := g.do(t, http.MethodPost, groups+"/"+strong+"/bindings", g.tokenOf(t, g.ownerID, `["admin:nb"]`),
		`{"project_id":"`+g.project+`","role_id":"`+g.roles["translator"]+`","languages":["fr"]}`)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), noLanguages)

	// A binding is named under its own group.
	rec = g.do(t, http.MethodDelete, groups+"/"+strong+"/bindings/other", owner, "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	rec = g.do(t, http.MethodDelete, groups+"/"+strong+"/bindings/"+strongBinding, owner, "")
	assert.Equal(t, http.StatusNoContent, rec.Code)
}

// Whoever takes a person out of a group, or a role from the group, holds what
// its members have without it.
func TestGroups_WhatIsLeftToTheMembersCounts(t *testing.T) {
	for _, tc := range []struct{ name, path string }{
		{"a person removed", "/members/u-sam"},
		{"the binding removed", "/bindings/bound"},
		{"the group deleted", ""},
	} {
		for workspace, refused := range map[platauth.Role]bool{platauth.RoleMember: true, platauth.RoleViewer: false} {
			t.Run(tc.name+" from a "+string(workspace), func(t *testing.T) {
				g := newGrantWorkspace(t)
				ctx := t.Context()
				g.join(t, standing{person: "sam", workspace: workspace})
				group := &platauth.Group{WorkspaceID: g.wsID, Name: "team"}
				require.NoError(t, g.srv.AuthStore.CreateGroup(ctx, group))
				require.NoError(t, g.srv.AuthStore.AddGroupMember(ctx, group.ID, "u-sam", nil))
				require.NoError(t, g.srv.AuthStore.AddGroupRoleBinding(ctx, &platauth.GroupRoleBinding{
					ID: "bound", GroupID: group.ID, WorkspaceID: g.wsID, ProjectID: g.project, RoleID: g.roles["translator"],
					Languages: []string{"nb"},
				}))
				rec := g.do(t, http.MethodDelete, "/api/v1/"+g.slug+"/groups/"+group.ID+tc.path,
					g.tokenOf(t, g.ownerID, `["admin:nb"]`), "")
				members, err := g.srv.AuthStore.ListGroupMembers(ctx, group.ID)
				require.NoError(t, err)
				bindings, err := g.srv.AuthStore.ListGroupRoleBindings(ctx, group.ID)
				require.NoError(t, err)
				if !refused {
					assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
					assert.Less(t, len(members)+len(bindings), 2)
					return
				}
				assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				assert.Contains(t, rec.Body.String(), "the person has their workspace role, which allows more here than you hold")
				assert.Equal(t, 2, len(members)+len(bindings), "the group is as it was")
			})
		}
	}
}

// A deny rule on a group ends for a person who leaves it, on the rule's project
// or on the whole workspace. Whoever takes them out holds what they then have,
// although no role of theirs changes.
func TestGroups_ADenyRuleThatEndsCounts(t *testing.T) {
	for _, project := range []string{"the project", ""} {
		for _, change := range []string{"/members/user-admin", ""} {
			t.Run(cmp.Or(project, "the workspace")+" by "+cmp.Or(change, "deleting the group"), func(t *testing.T) {
				g := newGrantWorkspace(t)
				ctx := t.Context()
				group := &platauth.Group{WorkspaceID: g.wsID, Name: "no terms"}
				require.NoError(t, g.srv.AuthStore.CreateGroup(ctx, group))
				require.NoError(t, g.srv.AuthStore.AddGroupMember(ctx, group.ID, "user-admin", nil))
				rule := &platauth.DenyRule{
					WorkspaceID: g.wsID, SubjectType: platauth.DenySubjectGroup, SubjectID: group.ID, DeniedPerms: platauth.PermManageTerms,
				}
				if project != "" {
					rule.ProjectID = g.project
				}
				require.NoError(t, g.srv.AuthStore.CreateDenyRule(ctx, rule, nil))
				path := "/api/v1/" + g.slug + "/groups/" + group.ID + change

				rec := g.do(t, http.MethodDelete, path, g.bearer["admin"], "")
				assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				assert.Contains(t, rec.Body.String(), "without this team the person has their workspace role, which allows more here than you hold")
				members, err := g.srv.AuthStore.ListGroupMembers(ctx, group.ID)
				require.NoError(t, err)
				assert.Equal(t, []string{"user-admin"}, members)

				rec = g.do(t, http.MethodDelete, path, g.bearer["owner"], "")
				assert.Equal(t, http.StatusNoContent, rec.Code, "somebody who holds it: %s", rec.Body.String())
			})
		}
	}
}

// A rule on the whole workspace takes something from a person in every project
// where they were given something, so each of those is judged when it ends, and
// not only their workspace role.
func TestGroups_AWorkspaceRuleThatEndsCountsInEachProject(t *testing.T) {
	for _, change := range []string{"/members/u-vera", ""} {
		t.Run("by "+cmp.Or(change, "deleting the group"), func(t *testing.T) {
			g := newGrantWorkspace(t)
			ctx := t.Context()
			g.join(t, standing{person: "vera", role: "reviewer", workspace: platauth.RoleViewer})
			group := &platauth.Group{WorkspaceID: g.wsID, Name: "no review"}
			require.NoError(t, g.srv.AuthStore.CreateGroup(ctx, group))
			require.NoError(t, g.srv.AuthStore.AddGroupMember(ctx, group.ID, "u-vera", nil))
			require.NoError(t, g.srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
				WorkspaceID: g.wsID, SubjectType: platauth.DenySubjectGroup, SubjectID: group.ID, DeniedPerms: platauth.PermReview,
			}, nil))
			path := "/api/v1/" + g.slug + "/groups/" + group.ID + change

			rec := g.do(t, http.MethodDelete, path, g.tokenOf(t, g.ownerID, `["admin:nb"]`), "")
			assert.Equal(t, http.StatusForbidden, rec.Code, "for nb, where the person reviews every language: %s", rec.Body.String())
			rec = g.do(t, http.MethodDelete, path, g.bearer["owner"], "")
			assert.Equal(t, http.StatusNoContent, rec.Code, "somebody who holds it: %s", rec.Body.String())
		})
	}
}

// Whoever gives a workspace role, changes it or takes it away holds on the
// workspace what the role holds there, with the workspace's override of it.
func TestWorkspaceRoles_StayWithinWhatTheCallerHolds(t *testing.T) {
	const (
		cannotGive   = "has workspace permissions that you do not have, so you cannot give it"
		cannotChange = "this member has workspace permissions that you do not have, so you cannot change or remove them"
	)
	limited := func(g *grantWorkspace, t *testing.T) string { return g.tokenOf(t, g.ownerID, `["admin:nb"]`) }
	region := func(g *grantWorkspace, t *testing.T) string { return g.tokenOf(t, g.ownerID, `["admin@brand=acme"]`) }
	full := func(g *grantWorkspace, t *testing.T) string { return g.tokenOf(t, g.ownerID, `["*"]`) }
	admin := func(g *grantWorkspace, _ *testing.T) string { return g.bearer["admin"] }
	override := func(role platauth.Role, perms platauth.Permission) func(*grantWorkspace, *testing.T) {
		return func(g *grantWorkspace, t *testing.T) {
			require.NoError(t, g.srv.AuthStore.SetWorkspaceRoleOverride(t.Context(), g.wsID, role, perms))
		}
	}
	const strongMember = platauth.PermViewContent | platauth.PermManageTerms
	adminWithoutTerms := override(platauth.RoleAdmin, platauth.PermAll&^platauth.PermManageTerms)
	memberWithTerms := override(platauth.RoleMember, strongMember)

	add, invite := `{"user_id":"user-outsider","role":"member"}`, `{"email":"new@example.com","role":"member"}`
	for _, tc := range []struct {
		name         string
		setup        []func(*grantWorkspace, *testing.T)
		by           func(*grantWorkspace, *testing.T) string
		method, path string
		body         string
		want         int
		refused      string
	}{
		{name: "a token limited to a language adds a member", by: limited, method: http.MethodPost, path: "/members", body: add, want: http.StatusForbidden, refused: cannotGive},
		{name: "a token limited to a region adds a member", by: region, method: http.MethodPost, path: "/members", body: add, want: http.StatusForbidden, refused: cannotGive},
		{name: "a full token adds a member", by: full, method: http.MethodPost, path: "/members", body: add, want: http.StatusCreated},
		{name: "a token limited to a language invites", by: limited, method: http.MethodPost, path: "/invites", body: invite, want: http.StatusForbidden, refused: cannotGive},
		{name: "a full token invites", by: full, method: http.MethodPost, path: "/invites", body: invite, want: http.StatusCreated},
		{name: "a token limited to a language invites an owner", by: limited, method: http.MethodPost, path: "/invites", body: `{"email":"new@example.com","role":"owner"}`, want: http.StatusForbidden, refused: cannotGive},
		{name: "a token limited to a language changes a role", by: limited, method: http.MethodPut, path: "/members/u-lead/role", body: `{"role":"viewer"}`, want: http.StatusForbidden, refused: cannotGive},
		{name: "a token limited to a language removes a member", by: limited, method: http.MethodDelete, path: "/members/u-lead", want: http.StatusForbidden, refused: cannotChange},
		{name: "a full token removes a member", by: full, method: http.MethodDelete, path: "/members/u-lead", want: http.StatusNoContent},

		{name: "an admin gives a role the workspace made stronger than theirs", setup: []func(*grantWorkspace, *testing.T){adminWithoutTerms, memberWithTerms}, by: admin, method: http.MethodPost, path: "/invites", body: invite, want: http.StatusForbidden, refused: cannotGive},
		{name: "an admin gives that role where it is as strong", setup: []func(*grantWorkspace, *testing.T){memberWithTerms}, by: admin, method: http.MethodPost, path: "/invites", body: invite, want: http.StatusCreated},
		{name: "an admin lowers a member with that role", setup: []func(*grantWorkspace, *testing.T){adminWithoutTerms, memberWithTerms}, by: admin, method: http.MethodPut, path: "/members/u-lead/role", body: `{"role":"viewer"}`, want: http.StatusForbidden, refused: cannotChange},
		{name: "an admin removes a member with that role", setup: []func(*grantWorkspace, *testing.T){adminWithoutTerms, memberWithTerms}, by: admin, method: http.MethodDelete, path: "/members/u-lead", want: http.StatusForbidden, refused: cannotChange},
		{name: "an admin gives a weaker role", setup: []func(*grantWorkspace, *testing.T){adminWithoutTerms, memberWithTerms}, by: admin, method: http.MethodPost, path: "/invites", body: `{"email":"new@example.com","role":"viewer"}`, want: http.StatusCreated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGrantWorkspace(t)
			for _, set := range tc.setup {
				set(g, t)
			}
			members, err := g.srv.AuthStore.ListMembers(t.Context(), g.wsID)
			require.NoError(t, err)
			invites := g.inviteCount(t)

			rec := g.do(t, tc.method, "/api/v1/"+g.slug+tc.path, tc.by(g, t), tc.body)

			assert.Equal(t, tc.want, rec.Code, rec.Body.String())
			if tc.refused == "" {
				return
			}
			assert.Contains(t, rec.Body.String(), tc.refused)
			after, err := g.srv.AuthStore.ListMembers(t.Context(), g.wsID)
			require.NoError(t, err)
			assert.ElementsMatch(t, members, after, "nobody's role changed")
			assert.Equal(t, invites, g.inviteCount(t))
		})
	}
}

// A role that somebody has stays. The memberships a deleted project left behind
// do not keep it.
func TestDeleteRole_InUse(t *testing.T) {
	g := newGrantWorkspace(t)
	ctx := t.Context()
	role := "/api/v1/" + g.slug + "/roles/" + g.roles["terms"]
	old := &platstore.Project{Name: "Old", WorkspaceID: g.wsID, DefaultSourceLanguage: "en"}
	require.NoError(t, g.srv.ContentStore.CreateProject(ctx, old))
	require.NoError(t, g.srv.AuthStore.AddProjectMember(ctx, &platauth.ProjectMembership{
		ProjectID: old.ID, UserID: "u-lead", RoleID: g.roles["terms"], WorkspaceID: g.wsID,
	}))
	group := &platauth.Group{WorkspaceID: g.wsID, Name: "team"}
	require.NoError(t, g.srv.AuthStore.CreateGroup(ctx, group))
	require.NoError(t, g.srv.AuthStore.AddGroupRoleBinding(ctx, &platauth.GroupRoleBinding{
		ID: "bound", GroupID: group.ID, WorkspaceID: g.wsID, ProjectID: g.project, RoleID: g.roles["terms"],
	}))
	refused := func(who string) {
		t.Helper()
		rec := g.do(t, http.MethodDelete, role, g.bearer["owner"], "")
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.JSONEq(t, `{"error":"this role is still in use by `+who+`: give them another role before you delete it","code":"role_in_use"}`, rec.Body.String())
		_, err := g.srv.AuthStore.GetRoleTemplate(ctx, g.wsID, g.roles["terms"])
		require.NoError(t, err)
	}

	refused("2 project memberships and 1 team assignment")
	require.NoError(t, g.srv.ContentStore.ArchiveProject(ctx, old.ID))
	rec := g.do(t, http.MethodDelete, role, g.bearer["owner"], "")
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "2 project memberships")
	assert.Contains(t, rec.Body.String(), "Archived projects count too, because they can be restored")
	require.NoError(t, g.srv.ContentStore.DeleteProject(ctx, old.ID))
	refused("1 project membership and 1 team assignment")
	require.NoError(t, g.srv.AuthStore.RemoveProjectMember(ctx, g.project, "u-acme", nil, nil))
	refused("1 team assignment")
	require.NoError(t, g.srv.AuthStore.RemoveGroupRoleBinding(ctx, g.wsID, "bound", nil))
	rec = g.do(t, http.MethodDelete, role, g.bearer["owner"], "")
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
}

// A grant that cannot be judged is not made.
func TestGrants_UnreadStandingGivesNothing(t *testing.T) {
	g := newGrantWorkspace(t)
	real := g.srv.AuthStore
	g.srv.AuthStore = overrideUnreadable{AuthStore: real}
	t.Cleanup(func() { g.srv.AuthStore = real })
	rec := g.do(t, http.MethodDelete, "/api/v1/"+g.slug+"/"+g.project+"/members/u-lead", g.bearer["owner"], "")
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.NotEmpty(t, g.membership(t, "u-lead"))
}
