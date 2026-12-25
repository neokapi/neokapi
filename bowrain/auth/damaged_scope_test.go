package auth

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A stored languages or coordinates value that does not parse fails every read
// that carries it. An empty scope reaches every language or every point, so
// reading a damaged value as empty would widen the grant; reading it as "no
// membership" would hand the caller the workspace role instead.
func TestDamagedScopeRowFailsTheRead(t *testing.T) {
	for _, tc := range []struct{ name, column, value string }{
		{"damaged languages", "languages", "not json"},
		{"null languages", "languages", "null"},
		{"damaged coordinates", "coordinates", "{broken"},
		{"null coordinates", "coordinates", "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := t.Context()
			seedWorkspace(t, s, "ws-1", "ws-1")
			require.NoError(t, s.SeedDefaultRoleTemplates(ctx, "ws-1"))
			roles, err := s.ListRoleTemplates(ctx, "ws-1")
			require.NoError(t, err)
			require.NotEmpty(t, roles)
			roleID := roles[0].ID

			seedUser(t, s, "direct", "direct@example.com")
			seedUser(t, s, "grouped", "grouped@example.com")
			require.NoError(t, s.AddProjectMember(ctx, &platauth.ProjectMembership{
				ProjectID: "proj-1", UserID: "direct", RoleID: roleID, WorkspaceID: "ws-1",
				Languages:   []string{"fr"},
				Coordinates: platauth.CoordinateFilter{"brand": "acme"},
			}))
			g := &platauth.Group{WorkspaceID: "ws-1", Name: "reviewers"}
			require.NoError(t, s.CreateGroup(ctx, g))
			require.NoError(t, s.AddGroupMember(ctx, g.ID, "grouped", nil))
			require.NoError(t, s.AddGroupRoleBinding(ctx, &platauth.GroupRoleBinding{
				GroupID: g.ID, WorkspaceID: "ws-1", ProjectID: "proj-1", RoleID: roleID,
				Languages:   []string{"fr"},
				Coordinates: platauth.CoordinateFilter{"brand": "acme"},
			}))

			require.NoError(t, s.AddProjectMember(ctx, &platauth.ProjectMembership{
				ProjectID: "proj-2", UserID: "direct", RoleID: roleID, WorkspaceID: "ws-1",
			}))

			// The scope as written reads back narrow.
			for _, user := range []string{"direct", "grouped"} {
				resolved, err := s.ResolveProjectPermissions(ctx, "proj-1", user)
				require.NoError(t, err)
				assert.Equal(t, []string{"fr"}, resolved.Languages)
				assert.False(t, resolved.Coordinates.Unconstrained())
			}

			for _, table := range []string{"project_members", "group_role_bindings"} {
				_, err := s.db.ExecContext(ctx,
					"UPDATE "+table+" SET "+tc.column+" = $1 WHERE project_id = 'proj-1'", tc.value)
				require.NoError(t, err)
			}

			for _, user := range []string{"direct", "grouped"} {
				resolved, err := s.ResolveProjectPermissions(ctx, "proj-1", user)
				require.Error(t, err, user)
				require.NotErrorIs(t, err, sql.ErrNoRows, user)
				assert.Nil(t, resolved, user)
			}
			// Of a member's other projects a damaged row says nothing.
			grants, err := s.ListProjectGrants(ctx, "direct")
			require.NoError(t, err)
			require.ErrorAs(t, grants["proj-1"].Err, new(*platauth.ScopeUnreadableError))
			assert.Nil(t, grants["proj-1"].Granted)
			require.NoError(t, grants["proj-2"].Err)
			assert.NotZero(t, grants["proj-2"].Granted.Permissions)
			_, err = s.GetProjectMembership(ctx, "proj-1", "direct")
			require.Error(t, err)
			require.NotErrorIs(t, err, sql.ErrNoRows)
			_, err = s.ListProjectMembers(ctx, "proj-1")
			require.Error(t, err)
			_, err = s.ListGroupRoleBindings(ctx, g.ID)
			require.Error(t, err)
		})
	}
}
