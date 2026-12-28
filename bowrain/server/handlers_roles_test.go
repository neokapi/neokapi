package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newRolesTestServer creates a test server with auth, a user as owner, and
// seeded default role templates.
func newRolesTestServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-roles-secret"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)

	ctx := t.Context()

	user := &platauth.User{Email: "admin@example.com", Name: "Admin"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, user))

	ws := &platauth.Workspace{Name: "Roles WS", Slug: "roles-ws", Plan: "team"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, ws))
	require.NoError(t, srv.AuthStore.AddMember(ctx, ws.ID, user.ID, platauth.RoleOwner))
	require.NoError(t, srv.AuthStore.SeedDefaultRoleTemplates(ctx, ws.ID))

	token, err := platauth.GenerateToken(user, cfg.JWTSecret, 1*time.Hour)
	require.NoError(t, err)

	return srv, token, ws.Slug
}

func TestListRoleTemplates(t *testing.T) {
	srv, jwt, wsSlug := newRolesTestServer(t)
	e := srv.GetEcho()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/"+wsSlug+"/roles", nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var roles []json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &roles))
	assert.Len(t, roles, len(platauth.DefaultRoleTemplates), "every built-in role is listed")
}

func TestCreateRoleTemplate(t *testing.T) {
	srv, jwt, wsSlug := newRolesTestServer(t)
	e := srv.GetEcho()

	body := `{"name":"custom-role","display_name":"Custom Role","description":"A custom role","permissions":["translate","review"],"position":10}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/roles",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusCreated, rec.Code)

	var created platauth.RoleTemplate
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.Equal(t, "custom-role", created.Name)
	assert.Equal(t, "Custom Role", created.DisplayName)
	assert.NotEmpty(t, created.ID)

	// Verify it appears in list (5 defaults + 1 custom = 6).
	req = httptest.NewRequest(http.MethodGet, "/api/v1/"+wsSlug+"/roles", nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var roles []json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &roles))
	assert.Len(t, roles, len(platauth.DefaultRoleTemplates)+1)
}

func TestUpdateRoleTemplate(t *testing.T) {
	srv, jwt, wsSlug := newRolesTestServer(t)
	e := srv.GetEcho()

	// Create a custom role to update.
	body := `{"name":"updatable","display_name":"Updatable","permissions":["translate"]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/roles",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)

	var created platauth.RoleTemplate
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

	// Update name and permissions.
	updateBody := `{"name":"updated-role","display_name":"Updated Role","permissions":["translate","review","manage_memory"]}`
	req = httptest.NewRequest(http.MethodPut, "/api/v1/"+wsSlug+"/roles/"+created.ID,
		strings.NewReader(updateBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var updated platauth.RoleTemplate
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &updated))
	assert.Equal(t, "updated-role", updated.Name)
	assert.Equal(t, "Updated Role", updated.DisplayName)
}

// A role keeps its place in the list when somebody changes something else of it,
// and the answer to the change has the names of its permissions, as the list has.
func TestUpdateRoleTemplateKeepsItsPlace(t *testing.T) {
	srv, jwt, wsSlug := newRolesTestServer(t)
	type role struct {
		ID              string   `json:"id"`
		Name            string   `json:"name"`
		PermissionNames []string `json:"permission_names"`
	}
	call := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/"+wsSlug+"/roles"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, rec.Body.String())
		return rec
	}
	list := func() (names []string, ids map[string]string) {
		t.Helper()
		ids = map[string]string{}
		for _, r := range decodeJSON[[]role](t, call(http.MethodGet, "", "", http.StatusOK)) {
			names = append(names, r.Name)
			ids[r.Name] = r.ID
		}
		return names, ids
	}

	created := decodeJSON[role](t, call(http.MethodPost, "", `{"name":"agency","display_name":"Agency","permissions":["translate"]}`, http.StatusCreated))
	assert.Equal(t, []string{"translate"}, created.PermissionNames)
	before, ids := list()
	assert.Equal(t, []string{"project-admin", "developer", "editor", "translator", "reviewer", "observer", "agency"}, before)

	changed := decodeJSON[role](t, call(http.MethodPut, "/"+ids["reviewer"], `{"display_name":"Approver","permissions":["view_content","review"]}`, http.StatusOK))
	assert.ElementsMatch(t, []string{"view_content", "review"}, changed.PermissionNames)
	after, _ := list()
	assert.Equal(t, before, after)

	call(http.MethodPut, "/"+ids["observer"], `{"position":1}`, http.StatusOK)
	moved, _ := list()
	assert.Equal(t, []string{"project-admin", "developer", "editor", "observer", "translator", "reviewer", "agency"}, moved)
}

func TestDeleteRoleTemplate(t *testing.T) {
	srv, jwt, wsSlug := newRolesTestServer(t)
	e := srv.GetEcho()

	// Create a custom (non-builtin) role to delete.
	body := `{"name":"deletable","display_name":"Deletable","permissions":["translate"]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/roles",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)

	var created platauth.RoleTemplate
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

	// Delete it.
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/"+wsSlug+"/roles/"+created.ID, nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)

	// Verify it's gone (back to the built-in roles).
	req = httptest.NewRequest(http.MethodGet, "/api/v1/"+wsSlug+"/roles", nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var roles []json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &roles))
	assert.Len(t, roles, len(platauth.DefaultRoleTemplates))
}

func TestDeleteBuiltinRoleTemplate(t *testing.T) {
	srv, jwt, wsSlug := newRolesTestServer(t)
	e := srv.GetEcho()

	// List roles to find a builtin ID.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/"+wsSlug+"/roles", nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var roles []platauth.RoleTemplate
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &roles))
	require.NotEmpty(t, roles)

	builtinID := roles[0].ID

	// Attempt to delete a builtin role — should fail.
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/"+wsSlug+"/roles/"+builtinID, nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}
