package server

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

const (
	ownerOnly = `{"error":"only an owner can make someone an owner or change an owner's membership","code":"owner_only"}`
	lastOwner = `{"error":"the workspace must keep an owner: make another member an owner first","code":"last_owner"}`
)

func (pw *policyWorkspace) roleOf(t *testing.T, userID string) platauth.Role {
	t.Helper()
	m, err := pw.srv.AuthStore.GetMembership(t.Context(), pw.wsID, userID)
	if err != nil {
		return ""
	}
	return m.Role
}

func (pw *policyWorkspace) inviteCount(t *testing.T) int {
	t.Helper()
	invites, err := pw.srv.AuthStore.ListInvites(t.Context(), pw.wsID)
	require.NoError(t, err)
	return len(invites)
}

// Only an owner makes an owner or changes an owner's membership, on every
// path that sets a workspace role.
func TestWorkspaceOwnership_OnlyAnOwnerGivesOrTakesIt(t *testing.T) {
	pw := newPolicyWorkspace(t)
	ws := "/api/v1/" + pw.slug
	admin := pw.byRole[platauth.RoleAdmin]
	owner := pw.byRole[platauth.RoleOwner]

	invitesBefore := pw.inviteCount(t)
	for _, tc := range []struct{ name, method, path, body string }{
		{"make a member an owner", http.MethodPut, "/members/user-member/role", `{"role":"owner"}`},
		{"add a user as an owner", http.MethodPost, "/members", `{"user_id":"user-outsider","role":"owner"}`},
		{"invite an owner", http.MethodPost, "/invites", `{"email":"new@example.com","role":"owner"}`},
		{"demote an owner", http.MethodPut, "/members/" + pw.ownerID + "/role", `{"role":"member"}`},
		{"remove an owner", http.MethodDelete, "/members/" + pw.ownerID, ``},
	} {
		t.Run("an admin may not "+tc.name, func(t *testing.T) {
			rec := pw.do(t, tc.method, ws+tc.path, admin, tc.body)
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.JSONEq(t, ownerOnly, rec.Body.String())
		})
	}
	assert.Equal(t, platauth.RoleMember, pw.roleOf(t, "user-member"))
	assert.Equal(t, platauth.Role(""), pw.roleOf(t, "user-outsider"))
	assert.Equal(t, platauth.RoleOwner, pw.roleOf(t, pw.ownerID))
	assert.Equal(t, invitesBefore, pw.inviteCount(t), "no invitation was stored")

	t.Run("an admin still manages the members who are not owners", func(t *testing.T) {
		rec := pw.do(t, http.MethodPut, ws+"/members/user-member/role", admin, `{"role":"viewer"}`)
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		rec = pw.do(t, http.MethodPost, ws+"/invites", admin, `{"email":"m@example.com","role":"member"}`)
		assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	})

	t.Run("the last owner can be neither demoted nor removed", func(t *testing.T) {
		rec := pw.do(t, http.MethodPut, ws+"/members/"+pw.ownerID+"/role", owner, `{"role":"admin"}`)
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.JSONEq(t, lastOwner, rec.Body.String())
		rec = pw.do(t, http.MethodDelete, ws+"/members/"+pw.ownerID, owner, "")
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.JSONEq(t, lastOwner, rec.Body.String())
		assert.Equal(t, platauth.RoleOwner, pw.roleOf(t, pw.ownerID))
	})

	t.Run("an owner makes another owner, who can then step down", func(t *testing.T) {
		rec := pw.do(t, http.MethodPut, ws+"/members/user-admin/role", owner, `{"role":"owner"}`)
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		rec = pw.do(t, http.MethodPut, ws+"/members/"+pw.ownerID+"/role", owner, `{"role":"admin"}`)
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, platauth.RoleAdmin, pw.roleOf(t, pw.ownerID))
		assert.Equal(t, platauth.RoleOwner, pw.roleOf(t, "user-admin"))
	})
}

// Two owners who demote or remove each other at the same moment leave one
// owner: the store keeps the last one whatever the order.
func TestWorkspaceOwnership_ConcurrentChangesKeepAnOwner(t *testing.T) {
	pw := newPolicyWorkspace(t)
	ctx := t.Context()
	store := pw.srv.AuthStore
	for round := range 10 {
		require.NoError(t, store.UpdateRole(ctx, pw.wsID, "user-admin", platauth.RoleOwner))
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, uid := range []string{pw.ownerID, "user-admin"} {
			wg.Go(func() {
				if round%2 == 0 {
					errs[i] = store.UpdateRole(ctx, pw.wsID, uid, platauth.RoleMember)
				} else {
					errs[i] = store.RemoveMember(ctx, pw.wsID, uid)
				}
			})
		}
		wg.Wait()
		refused := 0
		for _, err := range errs {
			if err != nil {
				require.ErrorIs(t, err, auth.ErrLastOwner, "round %d", round)
				refused++
			}
		}
		assert.Equal(t, 1, refused, "round %d: exactly one change is refused", round)
		members, err := store.ListMembers(ctx, pw.wsID)
		require.NoError(t, err)
		owners := []string{}
		for _, m := range members {
			if m.Role == platauth.RoleOwner {
				owners = append(owners, m.UserID)
			}
		}
		require.Len(t, owners, 1, "round %d", round)

		// Put the fixture back: the original owner owns, the admin is an admin.
		if owners[0] != pw.ownerID {
			if pw.roleOf(t, pw.ownerID) == "" {
				require.NoError(t, store.AddMember(ctx, pw.wsID, pw.ownerID, platauth.RoleOwner))
			} else {
				require.NoError(t, store.UpdateRole(ctx, pw.wsID, pw.ownerID, platauth.RoleOwner))
			}
		}
		if pw.roleOf(t, "user-admin") == "" {
			require.NoError(t, store.AddMember(ctx, pw.wsID, "user-admin", platauth.RoleAdmin))
		} else {
			require.NoError(t, store.UpdateRole(ctx, pw.wsID, "user-admin", platauth.RoleAdmin))
		}
	}
}

// Binding a role to a team grants its permissions to every member of the
// team, so it stays within the caller's own permissions as a role grant does.
func TestGroupBinding_StaysWithinTheCallersPermissions(t *testing.T) {
	pw := newPolicyWorkspace(t)
	ctx := t.Context()
	ws := "/api/v1/" + pw.slug
	owner := pw.byRole[platauth.RoleOwner]
	admin := pw.byRole[platauth.RoleAdmin]

	require.NoError(t, pw.srv.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "p-bind", Name: "Bind", WorkspaceID: pw.wsID, DefaultSourceLanguage: "en",
	}))
	mkID := func(path, body string) string {
		rec := pw.do(t, http.MethodPost, ws+path, owner, body)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var v struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v))
		return v.ID
	}
	memoryRole := mkID("/roles", `{"name":"memory keepers","permissions":["view_content","manage_memory"]}`)
	viewRole := mkID("/roles", `{"name":"viewers plus","permissions":["view_content"]}`)
	group := mkID("/groups", `{"name":"team"}`)

	require.NoError(t, pw.srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: pw.wsID, SubjectType: platauth.DenySubjectUser, SubjectID: "user-admin",
		DeniedPerms: platauth.PermManageMemory,
	}))
	bindings := func() int {
		list, err := pw.srv.AuthStore.ListGroupRoleBindings(ctx, group)
		require.NoError(t, err)
		return len(list)
	}

	rec := pw.do(t, http.MethodPost, ws+"/groups/"+group+"/bindings", admin,
		`{"project_id":"p-bind","role_id":"`+memoryRole+`"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.JSONEq(t, grantRefused, rec.Body.String())
	assert.Equal(t, 0, bindings(), "no binding was stored")

	rec = pw.do(t, http.MethodPost, ws+"/groups/"+group+"/bindings", admin,
		`{"project_id":"p-bind","role_id":"`+viewRole+`"}`)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = pw.do(t, http.MethodPost, ws+"/groups/"+group+"/bindings", owner,
		`{"project_id":"p-bind","role_id":"`+memoryRole+`"}`)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, 2, bindings())
}
