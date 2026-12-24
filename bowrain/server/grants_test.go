package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	require.NoError(t, g.srv.AuthStore.AddMember(ctx, g.wsID, u.ID, platauth.RoleMember))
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
	noRegion      = "cannot grant custody outside your own"
	holdsMore     = "this member holds more than you do in the project"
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
		{name: "one's own membership given up", by: "manager", method: http.MethodDelete, member: "manager"},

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
		{name: "a member who holds as much removed", by: "lead", method: http.MethodDelete, member: "sam", had: standing{role: "translator"}},
		{name: "a member with other languages removed", by: "norwegian", method: http.MethodDelete, member: "sam", had: standing{role: "translator", languages: []string{"fr"}}, refused: holdsMore},
		{name: "a member with the caller's language removed", by: "norwegian", method: http.MethodDelete, member: "sam", had: standing{role: "translator", languages: nb}},
		{name: "a member of another region removed", by: "acme", method: http.MethodDelete, member: "sam", had: standing{role: "terms", region: other}, refused: holdsMore},
		{name: "a member of the caller's region removed", by: "acme", method: http.MethodDelete, member: "sam", had: standing{role: "terms", region: support}},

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
	}))
	assert.Equal(t, http.StatusForbidden, add("kim", "terms"), "a deny rule on the project counts")
	assert.Equal(t, http.StatusCreated, add("kim", "lead"))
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
	}))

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
		assert.Contains(t, rec.Body.String(), "the group holds more than you do", tc.name)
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
