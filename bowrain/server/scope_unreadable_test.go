package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// damageScope stores a languages value that does not parse on one
// project membership.
func damageScope(t *testing.T, srv *Server, projectID, userID string) {
	t.Helper()
	db := srv.AuthStore.(*auth.PostgresAuthStore).DB()
	res, err := db.ExecContext(t.Context(),
		`UPDATE project_members SET languages = 'not json' WHERE project_id = $1 AND user_id = $2`,
		projectID, userID)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
}

func membersRequest(t *testing.T, srv *Server, method, path, bearer string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		require.NoError(t, err)
		body = strings.NewReader(string(b))
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, req)
	return rec
}

// A member whose stored project grant does not parse is refused with an
// answer that names the repair, not with a lookup failure to retry.
func TestScopeUnreadable_RefusedWithItsOwnAnswer(t *testing.T) {
	srv, owner, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()

	u := &platauth.User{Email: "scoped@example.com", Name: "Scoped"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
	require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, platauth.RoleMember))
	jwt, err := platauth.GenerateToken(u, "test-pm-secret", time.Hour)
	require.NoError(t, err)

	members := "/api/v1/" + wsSlug + "/" + pid + "/members"
	rec := membersRequest(t, srv, http.MethodPost, members, owner, map[string]any{
		"user_id": u.ID, "role_id": roleIDNamed(t, srv, wsID, "reviewer"), "languages": []string{"fr"},
	})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = membersRequest(t, srv, http.MethodGet, members, jwt, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	damageScope(t, srv, pid, u.ID)
	rec = membersRequest(t, srv, http.MethodGet, members, jwt, nil)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	var answer struct{ Error, Message string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	assert.Equal(t, codePermissionsScopeUnreadable, answer.Error)
	assert.Contains(t, answer.Message, "workspace admin must repair")
}

// A grant that makes somebody an editor of a part is refused when the seats
// cannot be counted, here because another member's stored grant does not parse.
func TestEditorSeatGuard_RefusesWhenMembersCannotBeListed(t *testing.T) {
	srv, owner, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()
	setPlan(t, srv, wsID, billing.PlanPro)

	newMember := func(email string) string {
		u := &platauth.User{Email: email, Name: email}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
		require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, platauth.RoleMember))
		return u.ID
	}
	other := newMember("other@example.com")
	candidate := newMember("candidate@example.com")

	members := "/api/v1/" + wsSlug + "/" + pid + "/members"
	rec := membersRequest(t, srv, http.MethodPost, members, owner, map[string]any{
		"user_id": other, "role_id": roleIDNamed(t, srv, wsID, "reviewer"),
	})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	damageScope(t, srv, pid, other)

	rec = membersRequest(t, srv, http.MethodPost, members, owner, map[string]any{
		"user_id": candidate, "role_id": roleIDNamed(t, srv, wsID, "project-admin"),
		"coordinates": map[string]string{"brand": "acme"},
	})
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), codeCustodianCountFailed)

	_, err := srv.AuthStore.GetProjectMembership(ctx, pid, candidate)
	require.ErrorIs(t, err, sql.ErrNoRows)
}
