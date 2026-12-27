package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

const workspaceRefused = `{"error":"insufficient workspace permissions","message":"Your role does not include this. Ask a workspace admin for access."}`

// workspaceTables are the tables the workspace routes write.
var workspaceTables = []string{
	"workspaces", "workspace_members", "workspace_invites", "role_templates", "groups", "group_members",
	"group_role_bindings", "deny_rules", "workspace_role_overrides", "sod_settings", "api_tokens",
}

// fingerprint is a digest of every row of the workspace tables, so a test can
// show that a refused request stored, changed and deleted nothing.
func (pw *policyWorkspace) fingerprint(t *testing.T) map[string]string {
	t.Helper()
	db := pw.srv.AuthStore.(*auth.PostgresAuthStore).DB()
	out := map[string]string{}
	for _, table := range workspaceTables {
		// A token's use stamps last_used_at; that is not a change the
		// request made.
		row := "t::text"
		if table == "api_tokens" {
			row = "(to_jsonb(t) - 'last_used_at')::text"
		}
		var sum string
		require.NoError(t, db.QueryRowContext(t.Context(),
			`SELECT coalesce(md5(string_agg(`+row+`, '|' ORDER BY `+row+`)), '') FROM `+table+` t`).Scan(&sum))
		out[table] = sum
	}
	return out
}

func decodeID(t *testing.T, body []byte) string {
	t.Helper()
	var v struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(body, &v))
	require.NotEmpty(t, v.ID, string(body))
	return v.ID
}

// The workspace's own routes judge the caller by what the caller may do on the
// workspace, as every project route does: a token's scopes and the deny rules
// that reach the caller count beside the workspace role.
func TestWorkspaceRoutes_JudgeTheCallersWorkspacePermissions(t *testing.T) {
	pw := newPolicyWorkspace(t)
	ctx := t.Context()
	owner := pw.byRole[platauth.RoleOwner]
	ws := "/api/v1/" + pw.slug

	// One of each thing the routes change, made by the owner signed in.
	require.NoError(t, pw.srv.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "p-perm", Name: "Perm", WorkspaceID: pw.wsID, DefaultSourceLanguage: "en",
	}))
	mk := func(method, path, body string) string {
		rec := pw.do(t, method, ws+path, owner, body)
		require.Contains(t, []int{http.StatusOK, http.StatusCreated}, rec.Code, "%s %s: %s", method, path, rec.Body.String())
		return decodeID(t, rec.Body.Bytes())
	}
	roleID := mk(http.MethodPost, "/roles", `{"name":"editors","permissions":["view_content"]}`)
	groupID := mk(http.MethodPost, "/groups", `{"name":"team"}`)
	require.Equal(t, http.StatusNoContent, pw.do(t, http.MethodPost, ws+"/groups/"+groupID+"/members", owner, `{"user_id":"user-member"}`).Code)
	bindingID := mk(http.MethodPost, "/groups/"+groupID+"/bindings", `{"project_id":"p-perm","role_id":"`+roleID+`"}`)
	denyID := mk(http.MethodPost, "/deny-rules", `{"subject_type":"role","subject_id":"viewer","permissions":["translate"]}`)
	inviteID := mk(http.MethodPost, "/invites", `{"email":"someone@example.com","role":"member"}`)

	readOnly := pw.mintToken(t, "read-only", `["read"]`)

	writes := []struct{ method, path, body string }{
		{http.MethodPut, "", `{"name":"Renamed"}`},
		{http.MethodPatch, "", `{"name":"Renamed"}`},
		{http.MethodDelete, "", ``},
		{http.MethodPost, "/members", `{"user_id":"user-member","role":"admin"}`},
		{http.MethodPut, "/members/user-member/role", `{"role":"admin"}`},
		{http.MethodDelete, "/members/user-member", ``},
		{http.MethodPost, "/invites", `{"email":"x@example.com","role":"admin"}`},
		{http.MethodGet, "/invites", ``},
		{http.MethodDelete, "/invites/" + inviteID, ``},
		{http.MethodPost, "/roles", `{"name":"r","permissions":["view_content"]}`},
		{http.MethodPut, "/roles/" + roleID, `{"permissions":["view_content","translate"]}`},
		{http.MethodDelete, "/roles/" + roleID, ``},
		{http.MethodPost, "/groups", `{"name":"g"}`},
		{http.MethodDelete, "/groups/" + groupID, ``},
		{http.MethodPost, "/groups/" + groupID + "/members", `{"user_id":"user-admin"}`},
		{http.MethodDelete, "/groups/" + groupID + "/members/user-member", ``},
		{http.MethodPost, "/groups/" + groupID + "/bindings", `{"project_id":"p-perm","role_id":"` + roleID + `"}`},
		{http.MethodDelete, "/groups/" + groupID + "/bindings/" + bindingID, ``},
		{http.MethodGet, "/deny-rules", ``},
		{http.MethodPost, "/deny-rules", `{"subject_type":"role","subject_id":"member","permissions":["translate"]}`},
		{http.MethodDelete, "/deny-rules/" + denyID, ``},
		{http.MethodGet, "/role-overrides", ``},
		{http.MethodPut, "/role-overrides/member", `{"permissions":["view_content"]}`},
		{http.MethodPut, "/sod", `{"mode":"block"}`},
	}

	t.Run("a read-scoped token changes nothing", func(t *testing.T) {
		before := pw.fingerprint(t)
		for _, w := range writes {
			rec := pw.do(t, w.method, ws+w.path, readOnly, w.body)
			assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s", w.method, w.path)
			assert.JSONEq(t, workspaceRefused, rec.Body.String(), "%s %s", w.method, w.path)
		}
		assert.Equal(t, before, pw.fingerprint(t), "nothing was stored, changed or deleted")
	})

	t.Run("a read-scoped token still reads", func(t *testing.T) {
		for _, path := range []string{"", "/members", "/roles", "/groups", "/groups/" + groupID + "/members", "/groups/" + groupID + "/bindings", "/sod"} {
			rec := pw.do(t, http.MethodGet, ws+path, readOnly, "")
			assert.Equal(t, http.StatusOK, rec.Code, "GET %s: %s", path, rec.Body.String())
		}
	})

	t.Run("a deny rule on the caller counts", func(t *testing.T) {
		require.NoError(t, pw.srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
			WorkspaceID: pw.wsID, SubjectType: platauth.DenySubjectUser, SubjectID: "user-admin",
			DeniedPerms: platauth.PermManageMembers,
		}, nil))
		before := pw.fingerprint(t)
		for _, w := range []struct{ method, path, body string }{
			{http.MethodPut, "/members/user-member/role", `{"role":"viewer"}`},
			{http.MethodPost, "/invites", `{"email":"y@example.com","role":"member"}`},
			{http.MethodPut, "/sod", `{"mode":"block"}`},
		} {
			rec := pw.do(t, w.method, ws+w.path, pw.byRole[platauth.RoleAdmin], w.body)
			assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s", w.method, w.path)
			assert.JSONEq(t, workspaceRefused, rec.Body.String(), "%s %s", w.method, w.path)
		}
		assert.Equal(t, before, pw.fingerprint(t), "nothing was stored, changed or deleted")

		// The owner, whom the rule does not reach, still manages members.
		rec := pw.do(t, http.MethodPut, ws+"/members/user-member/role", owner, `{"role":"viewer"}`)
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})
}

// A token is minted with no more than the credential minting it holds, and a
// member reaches only the tokens they issued.
func TestTokens_StayWithinTheirMinterAndOwner(t *testing.T) {
	pw := newPolicyWorkspace(t)
	tokens := "/api/v1/" + pw.slug + "/tokens"
	owner := pw.byRole[platauth.RoleOwner]
	member := pw.byRole[platauth.RoleMember]
	admin := pw.byRole[platauth.RoleAdmin]

	mint := func(bearer, body string) (int, map[string]any) {
		rec := pw.do(t, http.MethodPost, tokens, bearer, body)
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	t.Run("a scoped token mints only its own scopes", func(t *testing.T) {
		readOnly := pw.mintToken(t, "read-only", `["read"]`)
		before := pw.fingerprint(t)
		for _, body := range []string{
			`{"name":"wider","scopes":["contribute"]}`,
			`{"name":"everything","scopes":["*"]}`,
			`{"name":"mixed","scopes":["read","review"]}`,
		} {
			rec := pw.do(t, http.MethodPost, tokens, readOnly, body)
			assert.Equal(t, http.StatusForbidden, rec.Code, body)
			assert.JSONEq(t, `{"error":"a token can have only scopes that the credential creating it has","code":"scope_beyond_minter"}`,
				rec.Body.String(), body)
		}
		assert.Equal(t, before, pw.fingerprint(t), "no token was stored")

		code, out := mint(readOnly, `{"name":"same","scopes":["read"]}`)
		assert.Equal(t, http.StatusCreated, code)
		assert.Equal(t, `["read"]`, out["scopes"])
		code, out = mint(readOnly, `{"name":"unnamed scopes"}`)
		assert.Equal(t, http.StatusCreated, code)
		assert.Equal(t, `["read"]`, out["scopes"], "a token names no scopes and mints its own")
	})

	t.Run("a full-access token and a member signed in mint any scope", func(t *testing.T) {
		full := pw.mintToken(t, "full", `["*"]`)
		code, out := mint(full, `{"name":"from-full","scopes":["*"]}`)
		assert.Equal(t, http.StatusCreated, code)
		assert.Equal(t, `["*"]`, out["scopes"])
		code, out = mint(member, `{"name":"member-default"}`)
		assert.Equal(t, http.StatusCreated, code)
		assert.Equal(t, `["*"]`, out["scopes"])
	})

	// The member's own token, and one the owner issued.
	_, memberTok := mint(member, `{"name":"mine","scopes":["read"]}`)
	_, ownerTok := mint(owner, `{"name":"owners","scopes":["read"]}`)
	memberTokID, ownerTokID := memberTok["id"].(string), ownerTok["id"].(string)
	require.NotEmpty(t, memberTokID)
	require.NotEmpty(t, ownerTokID)

	listed := func(bearer string) []string {
		rec := pw.do(t, http.MethodGet, tokens, bearer, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var list []struct {
			ID     string `json:"id"`
			UserID string `json:"user_id"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
		ids := []string{}
		for _, tk := range list {
			ids = append(ids, tk.ID+"@"+tk.UserID)
		}
		return ids
	}

	t.Run("a member lists and revokes only their own tokens", func(t *testing.T) {
		for _, id := range listed(member) {
			assert.True(t, strings.HasSuffix(id, "@user-member"), "a member lists only their own tokens: %s", id)
		}
		assert.Contains(t, listed(member), memberTokID+"@user-member")

		rec := pw.do(t, http.MethodDelete, tokens+"/"+ownerTokID, member, "")
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.JSONEq(t, `{"error":"api token `+ownerTokID+` not found"}`, rec.Body.String())
		assert.Contains(t, listed(owner), ownerTokID+"@"+pw.ownerID, "the owner's token stands")

		rec = pw.do(t, http.MethodDelete, tokens+"/"+memberTokID, member, "")
		assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	})

	t.Run("an admin who manages members lists and revokes every token", func(t *testing.T) {
		_, again := mint(member, `{"name":"mine-again","scopes":["read"]}`)
		id := again["id"].(string)
		assert.Contains(t, listed(admin), id+"@user-member")
		rec := pw.do(t, http.MethodDelete, tokens+"/"+id, admin, "")
		assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

		// A deny rule on manage_members leaves the admin their own tokens.
		require.NoError(t, pw.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
			WorkspaceID: pw.wsID, SubjectType: platauth.DenySubjectUser, SubjectID: "user-admin",
			DeniedPerms: platauth.PermManageMembers,
		}, nil))
		assert.NotContains(t, listed(admin), ownerTokID+"@"+pw.ownerID)
		rec = pw.do(t, http.MethodDelete, tokens+"/"+ownerTokID, admin, "")
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.JSONEq(t, `{"error":"api token `+ownerTokID+` not found"}`, rec.Body.String())
	})
}
