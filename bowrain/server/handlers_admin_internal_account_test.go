package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bevent "github.com/neokapi/neokapi/bowrain/event"
)

// newAdminTestServer is a server whose admin API takes the session of the
// returned token, with a second member in the workspace.
func newAdminTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	cfg.AllowInsecureAdminAuth = true
	s := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, s)
	ws := &platauth.Workspace{ID: "test-ws", Name: "Test", Slug: "test", Type: platauth.WorkspaceTypeTeam}
	require.NoError(t, s.AuthStore.CreateWorkspace(t.Context(), ws))
	for id, role := range map[string]platauth.Role{"test-user": platauth.RoleOwner, "cy": platauth.RoleMember} {
		require.NoError(t, s.AuthStore.CreateUser(t.Context(), &platauth.User{ID: id, Email: id + "@example.com", Name: id}))
		require.NoError(t, s.AuthStore.AddMember(t.Context(), ws.ID, id, role))
	}
	token, err := platauth.GenerateSessionToken(&platauth.User{ID: "test-user", Email: "test-user@example.com"}, "s-1", cfg.JWTSecret, time.Hour)
	require.NoError(t, err)
	return s, token
}

// PostHog gets the mark of an account only from the server, and only while the
// person's answer is yes: when the mark changes, and when a marked person says
// yes.
func TestInternalAccountIsReportedAfterAYes(t *testing.T) {
	s, admin := newAdminTestServer(t)
	sent := sentToPostHog(t, s)
	mark := func(internal string) {
		t.Helper()
		code, got := callWithToken(t, s, admin, http.MethodPut, "/api/admin/users/test-user/internal-account", `{"internal_account":`+internal+`}`)
		require.Equal(t, http.StatusOK, code, "%v", got)
		assert.Equal(t, internal == "true", got["internal_account"])
	}
	answer := func(allowed string) {
		t.Helper()
		code, got := callWithToken(t, s, admin, http.MethodPut, "/api/v1/auth/me/usage-data", `{"allowed":`+allowed+`}`)
		require.Equal(t, http.StatusOK, code, "%v", got)
	}
	reported := func() []any {
		t.Helper()
		var marks []any
		for _, e := range sent() {
			assert.Equal(t, "$identify", e["event"])
			assert.Equal(t, "test-user", e["distinct_id"])
			set, _ := e["$set"].(map[string]any)
			assert.Len(t, set, 1, "the mark is all that is sent of the person: %v", e)
			marks = append(marks, set["$internal_or_test_user"])
		}
		return marks
	}

	mark("true")
	mark("false")
	mark("true")
	assert.Empty(t, reported(), "without an answer")
	answer("true")
	assert.Equal(t, []any{true}, reported(), "a marked person says yes")
	mark("true")
	assert.Empty(t, reported(), "the mark did not change")
	mark("false")
	mark("false")
	assert.Equal(t, []any{false}, reported(), "once, when the mark is removed")
	answer("true")
	assert.Empty(t, reported(), "a person without the mark says yes")
	mark("true")
	assert.Equal(t, []any{true}, reported(), "the mark is set after the yes")
	answer("false")
	mark("false")
	mark("true")
	assert.Empty(t, reported(), "after a no")
}

// The admin API returns the mark, and no route that an app reads does.
func TestInternalAccountIsShownOnlyToAdministrators(t *testing.T) {
	s, admin := newAdminTestServer(t)
	code, _ := callWithToken(t, s, admin, http.MethodPut, "/api/admin/users/cy/internal-account", `{"internal_account":true}`)
	require.Equal(t, http.StatusOK, code)
	code, _ = callWithToken(t, s, admin, http.MethodPut, "/api/admin/users/test-user/internal-account", `{"internal_account":true}`)
	require.Equal(t, http.StatusOK, code)

	_, one := callWithToken(t, s, admin, http.MethodGet, "/api/admin/users/cy", "")
	user, _ := one["user"].(map[string]any)
	assert.Equal(t, true, user["internal_account"])
	assert.Equal(t, "cy@example.com", user["email"])
	for _, path := range []string{"/api/admin/users", "/api/admin/users?q=cy"} {
		_, list := callWithToken(t, s, admin, http.MethodGet, path, "")
		users, _ := list["users"].([]any)
		require.NotEmpty(t, users)
		for _, u := range users {
			assert.Equal(t, true, u.(map[string]any)["internal_account"], path)
		}
	}

	// The apps find a person in the list of members: only the admin API searches
	// accounts.
	for _, path := range []string{"/api/v1/auth/me", "/api/v1/test/members"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", path, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"id":"test-user"`, path)
		assert.NotContains(t, rec.Body.String(), "internal", path)
	}
	account, err := json.Marshal(platauth.User{ID: "cy"})
	require.NoError(t, err)
	assert.NotContains(t, string(account), "internal", "the account as every other route returns it")
}

// The route of the mark has the guard of the admin API: a request without a
// sign-in changes nothing, and a server without an admin sign-in has no such
// route for a member either.
func TestInternalAccountRouteIsGuarded(t *testing.T) {
	put := func(s *Server, token string) int {
		req := httptest.NewRequest(http.MethodPut, "/api/admin/users/test-user/internal-account", strings.NewReader(`{"internal_account":true}`))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		marked, err := s.internalAccounts(t.Context(), "test-user")
		require.NoError(t, err)
		assert.Empty(t, marked)
		return rec.Code
	}
	withAdmin, _ := newAdminTestServer(t)
	assert.Equal(t, http.StatusUnauthorized, put(withAdmin, ""))
	withoutAdmin, member := newTestServer(t)
	assert.Equal(t, http.StatusNotFound, put(withoutAdmin, member))
}

// A change of the mark is in the audit log, with the administrator. A request
// that changes nothing is not, and no workspace's log shows the change.
func TestInternalAccountChangeIsAudited(t *testing.T) {
	s, admin := newAdminTestServer(t)
	log := bevent.NewAuditLogger(auditTestDB(t, s), s.EventBus)
	defer log.Close()
	call := func(user, body string) int {
		t.Helper()
		code, _ := callWithToken(t, s, admin, http.MethodPut, "/api/admin/users/"+user+"/internal-account", body)
		return code
	}
	require.Equal(t, http.StatusOK, call("cy", `{"internal_account":true}`))
	require.Equal(t, http.StatusOK, call("cy", `{"internal_account":true}`))
	assert.Equal(t, http.StatusNotFound, call("nobody", `{"internal_account":true}`))
	assert.Equal(t, http.StatusBadRequest, call("cy", `{}`))
	require.Equal(t, http.StatusOK, call("cy", `{"internal_account":false}`))

	var entries []bevent.AuditEntry
	require.Eventually(t, func() bool {
		var err error
		entries, err = log.QueryAuditLog(t.Context(), bevent.AuditQuery{EventType: string(platev.EventInternalAccountChanged)})
		return err == nil && len(entries) >= 2
	}, 3*time.Second, 20*time.Millisecond)
	require.Len(t, entries, 2)
	for _, e := range entries {
		assert.Equal(t, "test-user", e.Actor)
		assert.Equal(t, "cy", e.ResourceID)
		assert.Empty(t, e.WorkspaceID)
	}
	var after []string
	for _, e := range entries {
		var state map[string]string
		require.NoError(t, json.Unmarshal([]byte(e.After), &state))
		after = append(after, state["internal_account"])
	}
	assert.ElementsMatch(t, []string{"true", "false"}, after)
}
