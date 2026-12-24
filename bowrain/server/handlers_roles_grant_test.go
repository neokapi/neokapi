package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

const grantRefused = `{"error":"cannot grant permissions beyond your own"}`

// overrideUnreadable is an auth store whose role override reads fail.
type overrideUnreadable struct {
	auth.AuthStore
}

func (overrideUnreadable) GetWorkspaceRoleOverride(context.Context, string, platauth.Role) (platauth.Permission, bool, error) {
	return 0, false, errors.New("override read failed")
}

// withoutReference decodes an error body and drops its per-request reference.
func withoutReference(t *testing.T, body []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, json.Unmarshal(body, &out))
	delete(out, "reference")
	return out
}

// A role template or role override grants nothing the caller does not hold on
// the workspace: deny rules that reach the caller and an API token's scopes
// count, as they do on every other route, and permissions that cannot be read
// grant nothing.
func TestRoleGrants_StayWithinTheCallersPermissions(t *testing.T) {
	pw := newPolicyWorkspace(t)
	ctx := t.Context()
	admin := pw.byRole[platauth.RoleAdmin]
	roles := "/api/v1/" + pw.slug + "/roles"
	memberOverride := "/api/v1/" + pw.slug + "/role-overrides/member"

	// A template the owner made, for the update cases.
	rec := pw.do(t, http.MethodPost, roles, pw.byRole[platauth.RoleOwner], `{"name":"editors","permissions":["view_content"]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var tmpl struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tmpl))

	// The admin holds every permission until a deny rule takes manage_memory.
	rec = pw.do(t, http.MethodPost, roles, admin, `{"name":"before-deny","permissions":["manage_memory"]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.NoError(t, pw.srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: pw.wsID, SubjectType: platauth.DenySubjectUser, SubjectID: "user-admin",
		DeniedPerms: platauth.PermManageMemory,
	}, nil))

	t.Run("create refuses a permission a deny rule takes", func(t *testing.T) {
		rec := pw.do(t, http.MethodPost, roles, admin, `{"name":"sneaky","permissions":["view_content","manage_memory"]}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.JSONEq(t, grantRefused, rec.Body.String())
		rec = pw.do(t, http.MethodPost, roles, admin, `{"name":"plain","permissions":["view_content"]}`)
		assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	})

	t.Run("update refuses a permission a deny rule takes", func(t *testing.T) {
		rec := pw.do(t, http.MethodPut, roles+"/"+tmpl.ID, admin, `{"permissions":["view_content","manage_memory"]}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.JSONEq(t, grantRefused, rec.Body.String())
		got, err := pw.srv.AuthStore.GetRoleTemplate(ctx, pw.wsID, tmpl.ID)
		require.NoError(t, err)
		assert.Equal(t, platauth.PermViewContent, got.Permissions, "the template is unchanged")

		rec = pw.do(t, http.MethodPut, roles+"/"+tmpl.ID, admin, `{"permissions":["view_content","translate"]}`)
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})

	t.Run("override refuses a permission a deny rule takes", func(t *testing.T) {
		rec := pw.do(t, http.MethodPut, memberOverride, admin, `{"permissions":["view_content","manage_memory"]}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.JSONEq(t, grantRefused, rec.Body.String())
		_, ok, err := pw.srv.AuthStore.GetWorkspaceRoleOverride(ctx, pw.wsID, platauth.RoleMember)
		require.NoError(t, err)
		assert.False(t, ok, "no override was stored")

		rec = pw.do(t, http.MethodPut, memberOverride, admin, `{"permissions":["view_content","translate"]}`)
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})

	t.Run("an api token grants no more than its scopes", func(t *testing.T) {
		// Managing roles takes manage_members, which only the "admin" and "*"
		// scopes carry, so a narrower token is refused before any grant is
		// weighed, and stores nothing.
		token := pw.mintToken(t, "contribute-only", `["contribute"]`)
		overrideBefore, _, err := pw.srv.AuthStore.GetWorkspaceRoleOverride(ctx, pw.wsID, platauth.RoleMember)
		require.NoError(t, err)
		rec := pw.do(t, http.MethodPost, roles, token, `{"name":"by-token","permissions":["manage_project"]}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.JSONEq(t, workspaceRefused, rec.Body.String())
		rec = pw.do(t, http.MethodPut, memberOverride, token, `{"permissions":["manage_project"]}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.JSONEq(t, workspaceRefused, rec.Body.String())
		templates, err := pw.srv.AuthStore.ListRoleTemplates(ctx, pw.wsID)
		require.NoError(t, err)
		for _, rt := range templates {
			assert.NotEqual(t, "by-token", rt.Name, "no template was stored")
		}
		overrideAfter, _, err := pw.srv.AuthStore.GetWorkspaceRoleOverride(ctx, pw.wsID, platauth.RoleMember)
		require.NoError(t, err)
		assert.Equal(t, overrideBefore, overrideAfter, "the override is unchanged")

		// A token that may manage roles grants no more than its issuer holds:
		// the admin's own "admin" token cannot grant what a deny rule takes
		// from the admin.
		seed := sha256.Sum256([]byte("admin-token"))
		adminToken := "bwt_" + hex.EncodeToString(seed[:])
		hash := sha256.Sum256([]byte(adminToken))
		require.NoError(t, pw.srv.AuthStore.CreateAPIToken(ctx, &platauth.APIToken{
			UserID: "user-admin", WorkspaceID: pw.wsID, Name: "admin-token",
			TokenPrefix: adminToken[:8], Scopes: `["admin"]`,
		}, hex.EncodeToString(hash[:])))
		rec = pw.do(t, http.MethodPost, roles, adminToken, `{"name":"by-admin-token","permissions":["view_content","manage_memory"]}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.JSONEq(t, grantRefused, rec.Body.String())
		rec = pw.do(t, http.MethodPut, memberOverride, adminToken, `{"permissions":["view_content","manage_memory"]}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.JSONEq(t, grantRefused, rec.Body.String())
		overrideAfter, _, err = pw.srv.AuthStore.GetWorkspaceRoleOverride(ctx, pw.wsID, platauth.RoleMember)
		require.NoError(t, err)
		assert.Equal(t, overrideBefore, overrideAfter, "the override is unchanged")

		full := pw.mintToken(t, "full-access", `["*"]`)
		rec = pw.do(t, http.MethodPost, roles, full, `{"name":"by-full-token","permissions":["manage_project"]}`)
		assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	})

	t.Run("an override that cannot be read grants nothing", func(t *testing.T) {
		pw.srv.AuthStore = overrideUnreadable{AuthStore: pw.srv.AuthStore}
		t.Cleanup(func() { pw.srv.AuthStore = pw.srv.AuthStore.(overrideUnreadable).AuthStore })
		rec := pw.do(t, http.MethodPost, roles, admin, `{"name":"unread","permissions":["view_content"]}`)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, map[string]string{
			"error":   "permissions_lookup_failed",
			"message": "Your permissions could not be read just now. This is temporary, so try again.",
		},
			withoutReference(t, rec.Body.Bytes()))
	})
}

// A deny rule names only a project of its own workspace. Another workspace's
// project, or one that does not exist, gets the 404 a path naming it gets, and
// no rule is stored.
func TestDenyRule_NamesOnlyAProjectOfItsWorkspace(t *testing.T) {
	pw := newPolicyWorkspace(t)
	ctx := t.Context()
	owner := pw.byRole[platauth.RoleOwner]
	denyRules := "/api/v1/" + pw.slug + "/deny-rules"

	require.NoError(t, pw.srv.AuthStore.CreateWorkspace(ctx, &platauth.Workspace{
		ID: "elsewhere-ws", Name: "Elsewhere", Slug: "elsewhere", Type: platauth.WorkspaceTypeTeam,
	}))
	require.NoError(t, pw.srv.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "p-elsewhere", Name: "Elsewhere", WorkspaceID: "elsewhere-ws", DefaultSourceLanguage: "en",
	}))
	require.NoError(t, pw.srv.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "p-own", Name: "Own", WorkspaceID: pw.wsID, DefaultSourceLanguage: "en",
	}))

	body := func(projectID string) string {
		return `{"subject_type":"role","subject_id":"member","project_id":"` + projectID + `","permissions":["translate"]}`
	}
	for _, projectID := range []string{"p-elsewhere", "p-missing"} {
		rec := pw.do(t, http.MethodPost, denyRules, owner, body(projectID))
		assert.Equal(t, http.StatusNotFound, rec.Code, projectID)
		assert.JSONEq(t, `{"error":"project not found"}`, rec.Body.String(), projectID)
	}
	rules, err := pw.srv.AuthStore.ListDenyRules(ctx, pw.wsID)
	require.NoError(t, err)
	assert.Empty(t, rules, "no rule was stored")

	rec := pw.do(t, http.MethodPost, denyRules, owner, body("p-own"))
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = pw.do(t, http.MethodPost, denyRules, owner, `{"subject_type":"role","subject_id":"member","permissions":["translate"]}`)
	assert.Equal(t, http.StatusCreated, rec.Code, "a workspace-wide rule names no project")
}

// The four routes that take permissions by name refuse one that is none, and say
// which. Nothing is stored. A deny rule names at least one.
func TestPermissionNames_OnesThatAreNoneAreRefused(t *testing.T) {
	g := newGrantWorkspace(t)
	ctx := t.Context()
	people, err := g.srv.AuthStore.GetRoleTemplate(ctx, g.wsID, "role-people")
	require.NoError(t, err)
	templates, err := g.srv.AuthStore.ListRoleTemplates(ctx, g.wsID)
	require.NoError(t, err)
	for _, tc := range []struct{ method, path, body, says string }{
		{http.MethodPost, "/roles", `{"name":"x","permissions":["translate","reveiw"]}`, `unknown permission \"reveiw\"; the permissions are view_content, `},
		{http.MethodPut, "/roles/role-people", `{"display_name":"x","permissions":["translate","reveiw"]}`, `unknown permission \"reveiw\"`},
		{http.MethodPost, "/deny-rules", `{"subject_type":"role","subject_id":"member","permissions":["translate","reveiw"]}`, `unknown permission \"reveiw\"`},
		{http.MethodPut, "/role-overrides/member", `{"permissions":["translate","reveiw"]}`, `unknown permission \"reveiw\"`},
		{http.MethodPut, "/role-overrides/member", `{"permissions":["manage_tm"]}`, `unknown permission \"manage_tm\"`},
		{http.MethodPost, "/deny-rules", `{"subject_type":"role","subject_id":"member","permissions":[]}`, "name what the rule takes away"},
	} {
		rec := g.do(t, tc.method, "/api/v1/"+g.slug+tc.path, g.bearer["owner"], tc.body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "%s %s: %s", tc.method, tc.path, rec.Body.String())
		assert.Contains(t, rec.Body.String(), tc.says)
	}
	got, err := g.srv.AuthStore.GetRoleTemplate(ctx, g.wsID, "role-people")
	require.NoError(t, err)
	assert.Equal(t, people, got)
	after, err := g.srv.AuthStore.ListRoleTemplates(ctx, g.wsID)
	require.NoError(t, err)
	assert.Len(t, after, len(templates))
	rules, err := g.srv.AuthStore.ListDenyRules(ctx, g.wsID)
	require.NoError(t, err)
	assert.Empty(t, rules)
	overrides, err := g.srv.AuthStore.ListWorkspaceRoleOverrides(ctx, g.wsID)
	require.NoError(t, err)
	assert.Empty(t, overrides)
}
