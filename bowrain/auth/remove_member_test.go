package auth

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A member's roles in the projects of a workspace go with the membership. The
// roles in another workspace stay, and a refused removal changes nothing.
func TestRemoveMember_RemovesTheProjectRoles(t *testing.T) {
	s, _ := memberStore(t)
	ctx := t.Context()
	seedWorkspace(t, s, "ws-2", "ws-2")
	require.NoError(t, s.SeedDefaultRoleTemplates(ctx, "ws-2"))
	templates, err := s.ListRoleTemplates(ctx, "ws-2")
	require.NoError(t, err)
	require.NoError(t, s.AddProjectMember(ctx, &platauth.ProjectMembership{
		ProjectID: "proj-2", UserID: "sam", RoleID: templates[0].ID, WorkspaceID: "ws-2",
	}))
	require.NoError(t, s.AddMember(ctx, "ws-1", "sam", platauth.RoleAdmin))

	require.ErrorIs(t, s.RemoveMember(ctx, "ws-1", "sam", []platauth.Role{platauth.RoleMember}), ErrRoleBeyond)
	_, err = s.GetProjectMembership(ctx, "proj-1", "sam")
	require.NoError(t, err, "a refused removal leaves the project role")

	require.NoError(t, s.RemoveMember(ctx, "ws-1", "sam", platauth.WorkspaceRoles))
	_, err = s.GetMembership(ctx, "ws-1", "sam")
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = s.GetProjectMembership(ctx, "proj-1", "sam")
	require.ErrorIs(t, err, sql.ErrNoRows)
	other, err := s.GetProjectMembership(ctx, "proj-2", "sam")
	require.NoError(t, err)
	assert.Equal(t, "ws-2", other.WorkspaceID)
}
