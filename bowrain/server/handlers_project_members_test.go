package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newProjectMembersTestServer creates a test server with auth, a user as owner,
// seeded role templates, and a project. Returns the server, JWT, workspace slug,
// workspace ID, and project ID.
func newProjectMembersTestServer(t *testing.T) (*Server, string, string, string, string) {
	t.Helper()
	return newKeyedProjectMembersTestServer(t, "")
}

// newKeyedProjectMembersTestServer is newProjectMembersTestServer with the
// project created from a checkout whose context is keyed by key, as a
// checkout connecting from its recipe creates it. An empty key has the server
// mint one.
func newKeyedProjectMembersTestServer(t *testing.T, key string) (*Server, string, string, string, string) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-pm-secret"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)

	ctx := t.Context()

	user := &platauth.User{Email: "pm-admin@example.com", Name: "PM Admin"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, user))

	ws := &platauth.Workspace{Name: "PM WS", Slug: "pm-ws", Plan: "team"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, ws))
	require.NoError(t, srv.AuthStore.AddMember(ctx, ws.ID, user.ID, platauth.RoleOwner))
	require.NoError(t, srv.AuthStore.SeedDefaultRoleTemplates(ctx, ws.ID))

	token, err := platauth.GenerateToken(user, cfg.JWTSecret, 1*time.Hour)
	require.NoError(t, err)

	e := srv.GetEcho()

	// Create a project via the workspace-scoped editor route.
	body := `{"name":"Members Test","default_source_language":"en","target_languages":["fr","de"]`
	if key != "" {
		body += `,"context_key":"` + key + `"`
	}
	body += `}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/"+ws.Slug+"/projects",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, "create project: %s", rec.Body.String())

	var project store.Project
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &project))

	return srv, token, ws.Slug, ws.ID, project.ID
}

func TestListProjectMembers(t *testing.T) {
	srv, jwt, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	e := srv.GetEcho()

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/"+wsSlug+"/"+pid+"/members", nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var members []*platauth.ProjectMembership
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &members))
	// The creator is auto-added as a review-capable project member so governed
	// review has someone to assign to (the onboarding fix).
	require.Len(t, members, 1, "the project creator is auto-added as a member")
	rt, err := srv.AuthStore.GetRoleTemplate(t.Context(), wsID, members[0].RoleID)
	require.NoError(t, err)
	assert.True(t, rt.Permissions.Has(platauth.PermReview), "creator's role must be review-capable")
}

func TestAddProjectMember(t *testing.T) {
	srv, jwt, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	e := srv.GetEcho()
	ctx := t.Context()

	// Create a second user to add as member.
	member := &platauth.User{Email: "translator@example.com", Name: "Translator"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, member))

	// Find the translator role template.
	templates, err := srv.AuthStore.ListRoleTemplates(ctx, wsID)
	require.NoError(t, err)
	var translatorRoleID string
	for _, rt := range templates {
		if rt.Name == "translator" {
			translatorRoleID = rt.ID
			break
		}
	}
	require.NotEmpty(t, translatorRoleID, "translator role template should exist")

	body := `{"user_id":"` + member.ID + `","role_id":"` + translatorRoleID + `","languages":["fr"]}`
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/"+wsSlug+"/"+pid+"/members",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusCreated, rec.Code, "add member: %s", rec.Body.String())

	pm := decodeJSON[projectMember](t, rec)
	assert.Equal(t, "Translator", pm.User.Name, "the answer has the name that the list shows")
	assert.False(t, pm.CreatedAt.IsZero())
	assert.Equal(t, member.ID, pm.UserID)
	assert.Equal(t, translatorRoleID, pm.RoleID)
	assert.Equal(t, []string{"fr"}, pm.Languages)

	// Verify member appears in list.
	req = httptest.NewRequest(http.MethodGet,
		"/api/v1/"+wsSlug+"/"+pid+"/members", nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var members []*platauth.ProjectMembership
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &members))
	assert.Len(t, members, 2, "the auto-added creator plus the explicitly added member")
}

func TestUpdateProjectMember(t *testing.T) {
	srv, jwt, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	e := srv.GetEcho()
	ctx := t.Context()

	// Create a second user and add as member.
	member := &platauth.User{Email: "reviewer@example.com", Name: "Reviewer"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, member))

	templates, err := srv.AuthStore.ListRoleTemplates(ctx, wsID)
	require.NoError(t, err)
	var translatorRoleID, reviewerRoleID string
	for _, rt := range templates {
		switch rt.Name {
		case "translator":
			translatorRoleID = rt.ID
		case "reviewer":
			reviewerRoleID = rt.ID
		}
	}
	require.NotEmpty(t, translatorRoleID)
	require.NotEmpty(t, reviewerRoleID)

	// Add as translator.
	body := `{"user_id":"` + member.ID + `","role_id":"` + translatorRoleID + `","languages":["fr"]}`
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/"+wsSlug+"/"+pid+"/members",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)

	// Update to reviewer with different languages.
	updateBody := `{"role_id":"` + reviewerRoleID + `","languages":["fr","de"]}`
	req = httptest.NewRequest(http.MethodPut,
		"/api/v1/"+wsSlug+"/"+pid+"/members/"+member.ID,
		strings.NewReader(updateBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, "update member: %s", rec.Body.String())

	updated := decodeJSON[projectMember](t, rec)
	assert.Equal(t, "Reviewer", updated.User.Name, "the answer has the name that the list shows")
	assert.False(t, updated.CreatedAt.IsZero())
	assert.Equal(t, reviewerRoleID, updated.RoleID)
	assert.Equal(t, []string{"fr", "de"}, updated.Languages)
}

func TestRemoveProjectMember(t *testing.T) {
	srv, jwt, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	e := srv.GetEcho()
	ctx := t.Context()

	// Create and add a member.
	member := &platauth.User{Email: "removable@example.com", Name: "Removable"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, member))

	templates, err := srv.AuthStore.ListRoleTemplates(ctx, wsID)
	require.NoError(t, err)
	var roleID string
	for _, rt := range templates {
		if rt.Name == "translator" {
			roleID = rt.ID
			break
		}
	}

	body := `{"user_id":"` + member.ID + `","role_id":"` + roleID + `"}`
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/"+wsSlug+"/"+pid+"/members",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)

	// Remove the member.
	req = httptest.NewRequest(http.MethodDelete,
		"/api/v1/"+wsSlug+"/"+pid+"/members/"+member.ID, nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)

	// Verify member is removed.
	req = httptest.NewRequest(http.MethodGet,
		"/api/v1/"+wsSlug+"/"+pid+"/members", nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var members []*platauth.ProjectMembership
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &members))
	assert.Len(t, members, 1, "the auto-added creator remains after the added member is removed")
}
