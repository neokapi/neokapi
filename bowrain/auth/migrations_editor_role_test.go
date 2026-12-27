//go:build integration

package auth_test

import (
	"slices"
	"testing"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A workspace from before the role Editor gets it, equal to the one a new
// workspace gets, and the roles that people changed or made stay as they are.
func TestEditorRoleReachesAWorkspaceThatExists(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()

	at := slices.IndexFunc(auth.Migrations, func(m storage.Migration) bool { return m.Version == 15 })
	require.Positive(t, at)
	require.NoError(t, storage.MigratePostgresNS(db, "auth_schema_migrations", auth.Migrations[:at]))

	_, err := db.ExecContext(ctx, `
		INSERT INTO workspaces (id, name, slug) VALUES
			('ws-old', 'Old', 'old'), ('ws-own', 'Own', 'own'), ('ws-bare', 'Bare', 'bare');
		INSERT INTO role_templates (id, workspace_id, name, display_name, description, permissions, is_builtin, position) VALUES
			('r1', 'ws-old', 'project-admin', 'Project Admin', '', 131071, TRUE, 0),
			('r2', 'ws-old', 'developer', 'Engineer', 'Changed by an admin', 1, TRUE, 1),
			('r3', 'ws-old', 'translator', 'Translator', '', 5, TRUE, 2),
			('r4', 'ws-old', 'reviewer', 'Reviewer', '', 13, TRUE, 3),
			('r5', 'ws-old', 'observer', 'Observer', '', 1, TRUE, 4),
			('r6', 'ws-old', 'terms-only', 'Terms only', '', 17, FALSE, 9),
			('r7', 'ws-own', 'editor', 'Our editors', 'Made by an admin', 3, FALSE, 0);`)
	require.NoError(t, err)

	// Read without the store, which applies every migration when it opens.
	rows := func(ws string) []platauth.RoleTemplate {
		t.Helper()
		rs, err := db.QueryContext(ctx, `
			SELECT id, workspace_id, name, display_name, description, permissions, is_builtin, position, created_at, updated_at
			FROM role_templates WHERE workspace_id = $1 ORDER BY position, name`, ws)
		require.NoError(t, err)
		defer rs.Close()
		var roles []platauth.RoleTemplate
		for rs.Next() {
			var r platauth.RoleTemplate
			require.NoError(t, rs.Scan(&r.ID, &r.WorkspaceID, &r.Name, &r.DisplayName, &r.Description,
				&r.Permissions, &r.IsBuiltin, &r.Position, &r.CreatedAt, &r.UpdatedAt))
			roles = append(roles, r)
		}
		require.NoError(t, rs.Err())
		return roles
	}
	before := rows("ws-old")
	own := rows("ws-own")

	require.NoError(t, storage.MigratePostgresNS(db, "auth_schema_migrations", auth.Migrations))

	after := rows("ws-old")
	var names []string
	for _, r := range after {
		names = append(names, r.Name)
	}
	assert.Equal(t, []string{"project-admin", "developer", "editor", "translator", "reviewer", "observer", "terms-only"}, names)

	def := platauth.DefaultRoleTemplates[slices.IndexFunc(platauth.DefaultRoleTemplates,
		func(rt platauth.RoleTemplate) bool { return rt.Name == "editor" })]
	for _, ws := range []string{"ws-old", "ws-bare"} {
		roles := rows(ws)
		i := slices.IndexFunc(roles, func(r platauth.RoleTemplate) bool { return r.Name == "editor" })
		require.NotEqual(t, -1, i, ws)
		got := roles[i]
		assert.NotEmpty(t, got.ID, ws)
		want := def
		want.ID, want.WorkspaceID, want.CreatedAt, want.UpdatedAt = got.ID, ws, got.CreatedAt, got.UpdatedAt
		assert.Equal(t, want, got, ws)
	}

	kept := slices.DeleteFunc(slices.Clone(after), func(r platauth.RoleTemplate) bool { return r.Name == "editor" })
	assert.Equal(t, before, kept, "every other role stays as it was")
	assert.Equal(t, own, rows("ws-own"), "a workspace with a role named editor keeps its own")
}
