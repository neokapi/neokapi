package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// Accepting an invitation is recorded in the invitation's workspace, under the
// invitation's id. The code that admits a member appears nowhere in the event.
func TestAcceptInvite_AuditNamesTheInvitationAndItsWorkspace(t *testing.T) {
	srv, _, _, wsID, _ := newProjectMembersTestServer(t)
	ctx := t.Context()
	owner, err := srv.AuthStore.GetUserByEmail(ctx, "pm-admin@example.com")
	require.NoError(t, err)

	joiner := &platauth.User{Email: "joiner@example.com", Name: "Joiner"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, joiner))
	joinerJWT, err := platauth.GenerateToken(joiner, "test-pm-secret", time.Hour)
	require.NoError(t, err)

	inv := &platauth.Invite{
		WorkspaceID: wsID, Code: "join-code-1", Role: platauth.RoleMember, MaxUses: 1,
		CreatedBy: owner.ID, ExpiresAt: time.Now().Add(time.Hour),
	}
	require.NoError(t, srv.AuthStore.CreateInvite(ctx, inv))
	require.NotEmpty(t, inv.ID)

	events, stop := collectEvents(t, srv)
	defer stop()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/join/"+inv.Code, nil)
	req.Header.Set("Authorization", "Bearer "+joinerJWT)
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var ev platev.Event
	require.Eventually(t, func() bool {
		var ok bool
		ev, ok = findEvent(events(), platev.EventInviteAccepted)
		return ok
	}, 5*time.Second, 10*time.Millisecond)

	assert.Equal(t, inv.ID, ev.ResourceID)
	assert.Equal(t, wsID, ev.WorkspaceID)
	assert.Equal(t, joiner.ID, ev.Actor)
	for k, v := range ev.Data {
		assert.NotContains(t, v, inv.Code, "data field %s", k)
	}
}
