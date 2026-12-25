package principal_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// The other members of a workspace are listed for whoever owns it: those who
// hold one of the permissions on the workspace, and those who hold one in a
// project alone.
func TestOthers(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	owner, viewer := &platauth.User{Email: "ada@example.com", Name: "Ada"}, &platauth.User{Email: "vic@example.com", Name: "Vic"}
	for user, role := range map[*platauth.User]platauth.Role{owner: platauth.RoleOwner, viewer: platauth.RoleViewer} {
		require.NoError(t, f.store.CreateUser(ctx, user))
		require.NoError(t, f.store.AddMember(ctx, f.ws, user.ID, role))
	}
	listed := func(t *testing.T, store principal.MemberStore, who string, oneOf platauth.Permission) []string {
		t.Helper()
		others, owns, err := principal.Others(ctx, store, f.ws, who, oneOf)
		require.NoError(t, err)
		require.Equal(t, who == owner.ID, owns)
		var out []string
		for _, o := range others {
			out = append(out, o.UserID)
		}
		return out
	}

	assert.Equal(t, []string{f.users["admin"], f.users["pm"]}, listed(t, f.store, owner.ID, platauth.PermManageVoice),
		"the admin of the workspace first, then the admin of one project")
	assert.Empty(t, listed(t, f.store, f.users["admin"], platauth.PermManageVoice), "an admin does not own the workspace")
	assert.Empty(t, listed(t, f.store, "nobody", platauth.PermManageVoice))

	others, _, err := principal.Others(ctx, f.store, f.ws, owner.ID, platauth.PermManageVoice)
	require.NoError(t, err)
	for project, holds := range map[string]bool{"p-a": true, "p-b": false, "": false} {
		p, err := others[1].At(project)
		require.NoError(t, err)
		assert.Equal(t, holds, p.At(project).Has(platauth.PermManageVoice), "the admin of p-a, asked about %q", project)
	}

	t.Run("a member with one of the permissions is listed", func(t *testing.T) {
		require.NoError(t, f.store.SetWorkspaceRoleOverride(ctx, f.ws, platauth.RoleMember, translator&^platauth.PermManageTerms))
		assert.NotContains(t, listed(t, f.store, owner.ID, platauth.PermManageVoice|platauth.PermManageTerms), f.users["tr"])
		require.NoError(t, f.store.SetWorkspaceRoleOverride(ctx, f.ws, platauth.RoleMember, translator|platauth.PermManageTerms))
		assert.Contains(t, listed(t, f.store, owner.ID, platauth.PermManageVoice|platauth.PermManageTerms), f.users["tr"])
		assert.NotContains(t, listed(t, f.store, owner.ID, platauth.PermManageVoice), f.users["tr"])
	})
	t.Run("a role that cannot be read counts", func(t *testing.T) {
		assert.Contains(t, listed(t, rolesUnread{f.store}, owner.ID, platauth.PermManageVoice), viewer.ID)
	})
	t.Run("grants that cannot be read are an error", func(t *testing.T) {
		_, _, err := principal.Others(ctx, grantsUnread{f.store}, f.ws, owner.ID, platauth.PermManageVoice)
		require.Error(t, err)
	})
	t.Run("a member who left is not listed", func(t *testing.T) {
		require.NoError(t, f.store.RemoveMember(ctx, f.ws, f.users["pm"], platauth.WorkspaceRoles))
		assert.NotContains(t, listed(t, f.store, owner.ID, platauth.PermManageVoice), f.users["pm"],
			"their role in the project outlives the membership, and every request needs the membership")
	})
}

type rolesUnread struct{ principal.MemberStore }

func (rolesUnread) GetWorkspaceRoleOverride(context.Context, string, platauth.Role) (platauth.Permission, bool, error) {
	return 0, false, errors.New("connection reset")
}

type grantsUnread struct{ principal.MemberStore }

func (grantsUnread) ListProjectGrants(context.Context, string) (map[string]platauth.ProjectGrant, error) {
	return nil, errors.New("connection reset")
}
