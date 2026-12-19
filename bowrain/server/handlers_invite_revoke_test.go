package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// An invitation is revoked through the workspace it invites to. Revoking an
// invitation of another workspace, or one that does not exist, is not found
// and leaves every invitation in place.
func TestDeleteInvite_RevokesOnlyTheWorkspacesOwn(t *testing.T) {
	srv, ownerJWT, wsSlug, wsID, _ := newProjectMembersTestServer(t)
	ctx := t.Context()
	owner, err := srv.AuthStore.GetUserByEmail(ctx, "pm-admin@example.com")
	require.NoError(t, err)

	other := &platauth.Workspace{Name: "Other", Slug: "other-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, other))

	invite := func(workspaceID, code string) *platauth.Invite {
		inv := &platauth.Invite{
			WorkspaceID: workspaceID, Code: code, Role: platauth.RoleMember,
			CreatedBy: owner.ID, ExpiresAt: time.Now().Add(time.Hour),
		}
		require.NoError(t, srv.AuthStore.CreateInvite(ctx, inv))
		return inv
	}
	own := invite(wsID, "own-code")
	theirs := invite(other.ID, "their-code")

	revoke := func(t *testing.T, id string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/"+wsSlug+"/invites/"+id, nil)
		req.Header.Set("Authorization", "Bearer "+ownerJWT)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec.Code
	}
	invites := func(t *testing.T, workspaceID string) int {
		t.Helper()
		list, err := srv.AuthStore.ListInvites(ctx, workspaceID)
		require.NoError(t, err)
		return len(list)
	}

	assert.Equal(t, http.StatusNotFound, revoke(t, theirs.ID), "an invitation of another workspace")
	assert.Equal(t, http.StatusNotFound, revoke(t, "no-such-invite"), "an invitation that does not exist")
	assert.Equal(t, 1, invites(t, other.ID))
	assert.Equal(t, 1, invites(t, wsID))

	assert.Equal(t, http.StatusNoContent, revoke(t, own.ID))
	assert.Zero(t, invites(t, wsID))
	assert.Equal(t, 1, invites(t, other.ID))
}
