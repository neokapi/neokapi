package server

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// rule stores a deny rule, judged by nobody, and returns its route.
func (g *grantWorkspace) rule(t *testing.T, subject platauth.DenySubjectType, id, project string, denies platauth.Permission) string {
	t.Helper()
	r := &platauth.DenyRule{WorkspaceID: g.wsID, SubjectType: subject, SubjectID: id, ProjectID: project, DeniedPerms: denies}
	require.NoError(t, g.srv.AuthStore.CreateDenyRule(t.Context(), r, nil))
	return "/api/v1/" + g.slug + "/deny-rules/" + r.ID
}

// team makes a team of people.
func (g *grantWorkspace) team(t *testing.T, people ...string) string {
	t.Helper()
	group := &platauth.Group{WorkspaceID: g.wsID, Name: "team"}
	require.NoError(t, g.srv.AuthStore.CreateGroup(t.Context(), group))
	for _, id := range people {
		require.NoError(t, g.srv.AuthStore.AddGroupMember(t.Context(), group.ID, id, nil))
	}
	return group.ID
}

// Whoever removes a deny rule holds what the people it binds have afterwards:
// on its project, or for a rule on the whole workspace on the workspace and on
// every project where they were given something. A refusal keeps the rule.
func TestDenyRules_WhatIsLeftOnceARuleIsGone(t *testing.T) {
	const (
		terms  = platauth.PermManageTerms
		review = platauth.PermReview
	)
	for _, tc := range []struct {
		name string
		rule func(t *testing.T, g *grantWorkspace) string
		by   string // a person, or the scopes of an owner's token
		want int
	}{
		{"an admin's own rule", func(t *testing.T, g *grantWorkspace) string {
			return g.rule(t, platauth.DenySubjectUser, "user-admin", "", terms)
		}, "admin", http.StatusForbidden},
		{"an admin's own rule on a project", func(t *testing.T, g *grantWorkspace) string {
			return g.rule(t, platauth.DenySubjectUser, "user-admin", g.project, terms)
		}, "admin", http.StatusForbidden},
		{"a rule on the admins, by one", func(t *testing.T, g *grantWorkspace) string {
			return g.rule(t, platauth.DenySubjectRole, "admin", "", terms)
		}, "admin", http.StatusForbidden},
		{"a rule on an admin's team, by them", func(t *testing.T, g *grantWorkspace) string {
			return g.rule(t, platauth.DenySubjectGroup, g.team(t, "user-admin"), "", terms)
		}, "admin", http.StatusForbidden},
		{"a rule on the admins, by the owner", func(t *testing.T, g *grantWorkspace) string {
			return g.rule(t, platauth.DenySubjectRole, "admin", "", terms)
		}, "owner", http.StatusNoContent},
		{"a rule on a member, by an admin", func(t *testing.T, g *grantWorkspace) string {
			return g.rule(t, platauth.DenySubjectUser, "u-lead", g.project, platauth.PermTranslate)
		}, "admin", http.StatusNoContent},
		{"a rule on the members, by an admin", func(t *testing.T, g *grantWorkspace) string {
			return g.rule(t, platauth.DenySubjectRole, "member", "", platauth.PermTranslate)
		}, "admin", http.StatusNoContent},
		{"a rule on a member for somebody who was given more on one project", func(t *testing.T, g *grantWorkspace) string {
			g.join(t, standing{person: "vera", role: "reviewer", workspace: platauth.RoleViewer})
			return g.rule(t, platauth.DenySubjectUser, "u-vera", "", review)
		}, `["admin:nb"]`, http.StatusForbidden},
		{"the same with a token of full access", func(t *testing.T, g *grantWorkspace) string {
			g.join(t, standing{person: "vera", role: "reviewer", workspace: platauth.RoleViewer})
			return g.rule(t, platauth.DenySubjectUser, "u-vera", "", review)
		}, `["*"]`, http.StatusNoContent},
		{"a rule on a viewer who reviews nb", func(t *testing.T, g *grantWorkspace) string {
			g.join(t, standing{person: "vera", role: "reviewer", workspace: platauth.RoleViewer, languages: []string{"nb"}})
			return g.rule(t, platauth.DenySubjectUser, "u-vera", "", review)
		}, `["admin:nb"]`, http.StatusNoContent},
		{"a workspace rule for a caller who is denied something on one project", func(t *testing.T, g *grantWorkspace) string {
			g.join(t, standing{person: "vera", workspace: platauth.RoleAdmin})
			g.rule(t, platauth.DenySubjectUser, "user-admin", g.project, terms)
			return g.rule(t, platauth.DenySubjectUser, "u-vera", "", terms)
		}, "admin", http.StatusForbidden},
		{"a rule the workspace does not have", func(_ *testing.T, g *grantWorkspace) string {
			return "/api/v1/" + g.slug + "/deny-rules/none"
		}, "admin", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGrantWorkspace(t)
			path := tc.rule(t, g)
			before, err := g.srv.AuthStore.ListDenyRules(t.Context(), g.wsID)
			require.NoError(t, err)
			bearer := g.bearer[tc.by]
			if bearer == "" {
				bearer = g.tokenOf(t, g.ownerID, tc.by)
			}
			rec := g.do(t, http.MethodDelete, path, bearer, "")
			assert.Equal(t, tc.want, rec.Code, rec.Body.String())
			after, err := g.srv.AuthStore.ListDenyRules(t.Context(), g.wsID)
			require.NoError(t, err)
			if tc.want == http.StatusNoContent {
				assert.Len(t, after, len(before)-1)
			} else {
				assert.Len(t, after, len(before))
			}
			if tc.want == http.StatusForbidden {
				assert.Contains(t, rec.Body.String(), "without this rule somebody it binds has permissions that you do not have")
			}
		})
	}
}

// A workspace cannot lock itself: a rule on its owners, or an override of their
// role, takes from them everything but the way to undo it.
func TestDenyRules_AnOwnerAlwaysRemovesOne(t *testing.T) {
	g := newGrantWorkspace(t)
	rules := "/api/v1/" + g.slug + "/deny-rules"
	limited := g.tokenOf(t, g.ownerID, `["admin:nb"]`)
	for _, by := range []string{"signed in", `["*"]`} {
		path := g.rule(t, platauth.DenySubjectRole, "owner", "", platauth.PermAll)
		bearer := g.bearer["owner"]
		if by != "signed in" {
			bearer = g.tokenOf(t, g.ownerID, by)
		}
		rec := g.do(t, http.MethodPost, "/api/v1/"+g.slug+"/groups", bearer, `{"name":"x"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code, "the rule binds the owner: %s", rec.Body.String())
		rec = g.do(t, http.MethodDelete, path, limited, "")
		assert.Equal(t, http.StatusForbidden, rec.Code, "a token limited to a language: %s", rec.Body.String())
		rec = g.do(t, http.MethodGet, rules, bearer, "")
		assert.Equal(t, http.StatusOK, rec.Code, "%s: %s", by, rec.Body.String())
		rec = g.do(t, http.MethodDelete, path, bearer, "")
		assert.Equal(t, http.StatusNoContent, rec.Code, "%s: %s", by, rec.Body.String())
	}

	override := "/api/v1/" + g.slug + "/role-overrides/owner"
	require.NoError(t, g.srv.AuthStore.SetWorkspaceRoleOverride(t.Context(), g.wsID, platauth.RoleOwner, platauth.PermViewContent))
	rec := g.do(t, http.MethodPost, "/api/v1/"+g.slug+"/groups", g.bearer["owner"], `{"name":"x"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, "the override binds the owner: %s", rec.Body.String())
	rec = g.do(t, http.MethodPut, override, g.bearer["owner"], `{"permissions":["view_content","manage_project"]}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "the owner's role keeps manage_members: %s", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "the owner's role keeps manage_members")
	rec = g.do(t, http.MethodPut, override, g.bearer["owner"], `{"permissions":["view_content","manage_members"]}`)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = g.do(t, http.MethodPut, override, g.bearer["owner"], `{"permissions":[]}`)
	assert.Equal(t, http.StatusOK, rec.Code, "back to the built-in permissions: %s", rec.Body.String())
	_, stored, err := g.srv.AuthStore.GetWorkspaceRoleOverride(t.Context(), g.wsID, platauth.RoleOwner)
	require.NoError(t, err)
	assert.False(t, stored)
	rec = g.do(t, http.MethodPost, "/api/v1/"+g.slug+"/groups", g.bearer["owner"], `{"name":"x"}`)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

// A rule binds only people the caller may change, and what binds an owner is an
// owner's to make: a rule on them, on their role or on a team of theirs, a team
// that has a rule, and what their role holds.
func TestDenyRules_WhoMakesOne(t *testing.T) {
	const ownersOnly = "only an owner can"
	for _, tc := range []struct {
		name   string
		make   func(t *testing.T, g *grantWorkspace) (method, path, body string)
		by     string
		refuse string
	}{
		{"on the owner", onSubject("user", "OWNER"), "admin", ownersOnly},
		{"on the owner's role", onSubject("role", "owner"), "admin", ownersOnly},
		{"on a team with the owner in it", func(t *testing.T, g *grantWorkspace) (string, string, string) {
			return onSubject("group", g.team(t, "u-lead", g.ownerID))(t, g)
		}, "admin", ownersOnly},
		{"on a member", onSubject("user", "u-lead"), "admin", ""},
		{"on the members", onSubject("role", "member"), "admin", ""},
		{"on a team of members", func(t *testing.T, g *grantWorkspace) (string, string, string) {
			return onSubject("group", g.team(t, "u-lead"))(t, g)
		}, "admin", ""},
		{"on an admin, by one who is denied something", func(t *testing.T, g *grantWorkspace) (string, string, string) {
			g.join(t, standing{person: "vera", workspace: platauth.RoleAdmin})
			g.rule(t, platauth.DenySubjectUser, "user-admin", "", platauth.PermManageTerms)
			return onSubject("user", "u-vera")(t, g)
		}, "admin", "has workspace permissions that you do not have"},
		{"the owner added to a team with a rule", func(t *testing.T, g *grantWorkspace) (string, string, string) {
			team := g.team(t)
			g.rule(t, platauth.DenySubjectGroup, team, "", platauth.PermManageTerms)
			return http.MethodPost, "/groups/" + team + "/members", fmt.Sprintf(`{"user_id":%q}`, g.ownerID)
		}, "admin", ownersOnly},
		{"a member added to a team with a rule", func(t *testing.T, g *grantWorkspace) (string, string, string) {
			team := g.team(t)
			g.rule(t, platauth.DenySubjectGroup, team, "", platauth.PermManageTerms)
			return http.MethodPost, "/groups/" + team + "/members", `{"user_id":"u-lead"}`
		}, "admin", ""},
		{"the owner added to a team without one", func(t *testing.T, g *grantWorkspace) (string, string, string) {
			return http.MethodPost, "/groups/" + g.team(t) + "/members", fmt.Sprintf(`{"user_id":%q}`, g.ownerID)
		}, "admin", ""},
		{"an override of the owner's role", func(*testing.T, *grantWorkspace) (string, string, string) {
			return http.MethodPut, "/role-overrides/owner", `{"permissions":["view_content","manage_members"]}`
		}, "admin", ownerRoleMessage},
		{"an override of a member's role", func(*testing.T, *grantWorkspace) (string, string, string) {
			return http.MethodPut, "/role-overrides/member", `{"permissions":["view_content"]}`
		}, "admin", ""},
		{"an override of the admins' role by one who is denied something", func(t *testing.T, g *grantWorkspace) (string, string, string) {
			g.rule(t, platauth.DenySubjectUser, "user-admin", "", platauth.PermManageTerms)
			return http.MethodPut, "/role-overrides/admin", `{"permissions":["view_content"]}`
		}, "admin", "so you cannot change it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGrantWorkspace(t)
			method, path, body := tc.make(t, g)
			path = "/api/v1/" + g.slug + path
			rec := g.do(t, method, path, g.bearer[tc.by], body)
			if tc.refuse == "" {
				assert.Less(t, rec.Code, http.StatusMultipleChoices, rec.Body.String())
				return
			}
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tc.refuse)
			rec = g.do(t, method, path, g.bearer["owner"], body)
			assert.Less(t, rec.Code, http.StatusMultipleChoices, "by the owner: %s", rec.Body.String())
		})
	}
}

// A change of what a role template gives lies within the caller before and
// after it, in the workspace and on every project that uses the role. A request
// that leaves the permissions as they are changes only names.
func TestRoleTemplates_AChangeLiesWithinTheCaller(t *testing.T) {
	const (
		view  = platauth.PermViewContent
		terms = platauth.PermManageTerms
	)
	for _, tc := range []struct {
		name    string
		holds   platauth.Permission // what the role gives before the request
		denies  string              // where a rule takes manage_terms from the admin: "workspace" or "project"
		used    bool                // whether somebody holds the role on the project
		body    string
		refuse  string
		becomes platauth.Permission
	}{
		{"taking what the caller does not hold", view | terms, "workspace", false, `{"permissions":["view_content"]}`, "this role has permissions that you do not have", 0},
		{"giving what the caller does not hold", view, "workspace", false, `{"permissions":["view_content","manage_terms"]}`, "cannot grant permissions beyond your own", 0},
		{"names only", view | terms, "workspace", false, `{"display_name":"Wording"}`, "", view | terms},
		{"names, with the permissions as they are", view | terms, "workspace", false, `{"display_name":"Wording","permissions":["manage_terms","view_content"]}`, "", view | terms},
		{"giving it where the caller holds less", view, "project", true, `{"permissions":["view_content","manage_terms"]}`, "this role is used in a project where you hold less than that", 0},
		{"taking it where the caller holds less", view | terms, "project", true, `{"permissions":["view_content"]}`, "this role has permissions that you do not have", 0},
		{"a role that project does not use", view, "project", false, `{"permissions":["view_content","manage_terms"]}`, "", view | terms},
		{"within the caller everywhere", view, "", true, `{"permissions":["view_content","manage_terms"]}`, "", view | terms},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGrantWorkspace(t)
			ctx := t.Context()
			require.NoError(t, g.srv.AuthStore.CreateRoleTemplate(ctx, &platauth.RoleTemplate{
				ID: "words", WorkspaceID: g.wsID, Name: "words", DisplayName: "Words", Permissions: tc.holds,
			}))
			if tc.used {
				g.roles["words"] = "words"
				g.join(t, standing{person: "vera", role: "words"})
			}
			switch tc.denies {
			case "workspace":
				g.rule(t, platauth.DenySubjectUser, "user-admin", "", terms)
			case "project":
				g.rule(t, platauth.DenySubjectUser, "user-admin", g.project, terms)
			}
			path := "/api/v1/" + g.slug + "/roles/words"
			rec := g.do(t, http.MethodPut, path, g.bearer["admin"], tc.body)
			got, err := g.srv.AuthStore.GetRoleTemplate(ctx, g.wsID, "words")
			require.NoError(t, err)
			if tc.refuse == "" {
				assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				assert.Equal(t, tc.becomes, got.Permissions)
				return
			}
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tc.refuse)
			assert.NotContains(t, rec.Body.String(), g.project)
			assert.Equal(t, tc.holds, got.Permissions)
			assert.Equal(t, "Words", got.DisplayName)
			rec = g.do(t, http.MethodPut, path, g.bearer["owner"], tc.body)
			assert.Equal(t, http.StatusOK, rec.Code, "by the owner: %s", rec.Body.String())
		})
	}
}

// onSubject asks for a rule on somebody. OWNER stands for the owner's id.
func onSubject(kind, id string) func(*testing.T, *grantWorkspace) (string, string, string) {
	return func(_ *testing.T, g *grantWorkspace) (string, string, string) {
		if id == "OWNER" {
			id = g.ownerID
		}
		return http.MethodPost, "/deny-rules", fmt.Sprintf(`{"subject_type":%q,"subject_id":%q,"permissions":["manage_terms"]}`, kind, id)
	}
}
