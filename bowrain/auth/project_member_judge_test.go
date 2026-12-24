package auth

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// memberStore is a store with one member of proj-1, a translator into French.
func memberStore(t *testing.T) (*PostgresAuthStore, map[string]string) {
	t.Helper()
	s := newTestStore(t)
	ctx := t.Context()
	seedWorkspace(t, s, "ws-1", "ws-1")
	require.NoError(t, s.SeedDefaultRoleTemplates(ctx, "ws-1"))
	templates, err := s.ListRoleTemplates(ctx, "ws-1")
	require.NoError(t, err)
	roles := map[string]string{}
	for _, rt := range templates {
		roles[rt.Name] = rt.ID
	}
	seedUser(t, s, "sam", "sam@example.com")
	require.NoError(t, s.AddProjectMember(ctx, &platauth.ProjectMembership{
		ProjectID: "proj-1", UserID: "sam", RoleID: roles["translator"], WorkspaceID: "ws-1", Languages: []string{"fr"},
	}))
	return s, roles
}

// waitsForALock returns once a statement of the database waits for a lock.
func waitsForALock(t *testing.T, s *PostgresAuthStore) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waiting int
		err := s.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
		return err == nil && waiting > 0
	}, 10*time.Second, 5*time.Millisecond, "a change waits for the one before it")
}

var errHoldsMore = errors.New("holds more")

// within refuses a membership that grants more than have.
func within(have platauth.ResolvedPermission) platauth.GrantJudge {
	return func(present platauth.ResolvedPermission) error {
		if present.Beyond(have) != platauth.GrantWithin {
			return errHoldsMore
		}
		return nil
	}
}

var translatesFrench = platauth.ResolvedPermission{
	Permissions: platauth.PermViewContent | platauth.PermTranslate, Languages: []string{"fr"},
}

// The membership is judged as it is when the change is made: a role given
// while the change waits for it counts.
func TestProjectMemberChange_JudgesWhatCommittedBefore(t *testing.T) {
	for _, change := range []string{"update", "remove"} {
		t.Run(change, func(t *testing.T) {
			s, roles := memberStore(t)
			ctx := t.Context()
			apply := func() error {
				if change == "remove" {
					return s.RemoveProjectMember(ctx, "proj-1", "sam", within(translatesFrench), nil)
				}
				return s.UpdateProjectMember(ctx, &platauth.ProjectMembership{
					ProjectID: "proj-1", UserID: "sam", RoleID: roles["observer"], WorkspaceID: "ws-1", Languages: []string{"fr"},
				}, within(translatesFrench))
			}

			tx, err := s.db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(ctx, `UPDATE project_members SET role_id = $1 WHERE user_id = 'sam'`, roles["project-admin"])
			require.NoError(t, err)

			answered := make(chan error, 1)
			go func() { answered <- apply() }()
			waitsForALock(t, s)
			require.NoError(t, tx.Commit())

			require.ErrorIs(t, <-answered, errHoldsMore)
			m, err := s.GetProjectMembership(ctx, "proj-1", "sam")
			require.NoError(t, err)
			assert.Equal(t, roles["project-admin"], m.RoleID, "the membership keeps the role it was given")
		})
	}
}

func TestProjectMemberChange_OfWhatIsMissingOrDamaged(t *testing.T) {
	everything := platauth.ResolvedPermission{Permissions: platauth.PermAll}

	t.Run("no such member", func(t *testing.T) {
		s, _ := memberStore(t)
		require.ErrorIs(t, s.RemoveProjectMember(t.Context(), "proj-1", "nobody", within(everything), nil), sql.ErrNoRows)
	})

	t.Run("a role that is gone grants nothing", func(t *testing.T) {
		s, _ := memberStore(t)
		_, err := s.db.ExecContext(t.Context(), `UPDATE project_members SET role_id = 'gone'`)
		require.NoError(t, err)
		require.NoError(t, s.RemoveProjectMember(t.Context(), "proj-1", "sam", within(platauth.ResolvedPermission{}), nil))
	})

	for _, column := range []string{"languages", "coordinates"} {
		t.Run(column+" that do not parse are judged as all of them", func(t *testing.T) {
			s, _ := memberStore(t)
			_, err := s.db.ExecContext(t.Context(), `UPDATE project_members SET `+column+` = '{broken'`)
			require.NoError(t, err)
			narrow := translatesFrench
			narrow.Coordinates = platauth.CoordinateReach{{"brand": "acme"}}
			require.ErrorIs(t, s.RemoveProjectMember(t.Context(), "proj-1", "sam", within(narrow), nil), errHoldsMore)
			require.NoError(t, s.RemoveProjectMember(t.Context(), "proj-1", "sam", within(everything), nil),
				"whoever holds the whole project repairs the row")
		})
	}
}

// The judge of what is left reads the change it judges, and its refusal undoes
// the change.
func TestRemoveProjectMember_JudgesWhatIsLeft(t *testing.T) {
	s, _ := memberStore(t)
	ctx := t.Context()
	var left error
	err := s.RemoveProjectMember(ctx, "proj-1", "sam", nil, func(ctx context.Context, after AuthStore) error {
		_, left = after.ResolveProjectPermissions(ctx, "proj-1", "sam")
		return errHoldsMore
	})
	require.ErrorIs(t, err, errHoldsMore)
	require.ErrorIs(t, left, sql.ErrNoRows, "the membership is gone for the judge")
	_, err = s.GetProjectMembership(ctx, "proj-1", "sam")
	require.NoError(t, err, "and is back after the refusal")
}

// A role is given or deleted, never both: whichever comes second sees the
// first.
func TestDeleteRoleTemplate_AgainstARoleGiven(t *testing.T) {
	gives := map[string]func(s *PostgresAuthStore, ctx context.Context, role string) error{
		"a membership": func(s *PostgresAuthStore, ctx context.Context, role string) error {
			return s.AddProjectMember(ctx, &platauth.ProjectMembership{ProjectID: "proj-2", UserID: "sam", RoleID: role, WorkspaceID: "ws-1"})
		},
		"a membership changed": func(s *PostgresAuthStore, ctx context.Context, role string) error {
			return s.UpdateProjectMember(ctx, &platauth.ProjectMembership{ProjectID: "proj-1", UserID: "sam", RoleID: role, WorkspaceID: "ws-1"}, nil)
		},
		"a group's binding": func(s *PostgresAuthStore, ctx context.Context, role string) error {
			return s.AddGroupRoleBinding(ctx, &platauth.GroupRoleBinding{GroupID: "team", ProjectID: "proj-1", RoleID: role, WorkspaceID: "ws-1"})
		},
	}
	setup := func(t *testing.T) *PostgresAuthStore {
		s, _ := memberStore(t)
		require.NoError(t, s.CreateGroup(t.Context(), &platauth.Group{ID: "team", WorkspaceID: "ws-1", Name: "team"}))
		require.NoError(t, s.CreateRoleTemplate(t.Context(), &platauth.RoleTemplate{
			ID: "custom", WorkspaceID: "ws-1", Name: "custom", Permissions: platauth.PermViewContent,
		}))
		return s
	}
	for name, give := range gives {
		t.Run(name+" after the deletion", func(t *testing.T) {
			s := setup(t)
			ctx := t.Context()
			tx, err := s.db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(ctx, `DELETE FROM role_templates WHERE id = 'custom'`)
			require.NoError(t, err)
			answered := make(chan error, 1)
			go func() { answered <- give(s, ctx, "custom") }()
			waitsForALock(t, s)
			require.NoError(t, tx.Commit())
			require.ErrorIs(t, <-answered, ErrRoleGone)
		})
		t.Run(name+" keeps the role", func(t *testing.T) {
			s := setup(t)
			require.NoError(t, give(s, t.Context(), "custom"))
			_, ok := errors.AsType[*RoleInUseError](s.DeleteRoleTemplate(t.Context(), "ws-1", "custom", nil))
			assert.True(t, ok)
			require.NoError(t, s.DeleteRoleTemplate(t.Context(), "ws-1", "custom", []string{"proj-1", "proj-2"}),
				"the uses on a deleted project do not count")
		})
	}

	t.Run("a role that is being given is deleted once that is done", func(t *testing.T) {
		s := setup(t)
		ctx := t.Context()
		tx, err := s.db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		// The statement that gives the role holds it until it commits.
		_, err = tx.ExecContext(ctx, `SELECT 1 FROM role_templates WHERE id = 'custom' FOR KEY SHARE`)
		require.NoError(t, err)
		answered := make(chan error, 1)
		go func() { answered <- s.DeleteRoleTemplate(ctx, "ws-1", "custom", nil) }()
		waitsForALock(t, s)
		_, err = tx.ExecContext(ctx, `INSERT INTO project_members (project_id, user_id, role_id, workspace_id) VALUES ('proj-2', 'sam', 'custom', 'ws-1')`)
		require.NoError(t, err)
		require.NoError(t, tx.Commit())
		used, ok := errors.AsType[*RoleInUseError](<-answered)
		require.True(t, ok)
		assert.Equal(t, map[string]int{"proj-2": 1}, used.Members)
	})
}

// Two changes to a role template are made one after the other, so a change of
// its names keeps the permissions the change before it gave.
func TestUpdateRoleTemplate_InTurn(t *testing.T) {
	s, _ := memberStore(t)
	ctx := t.Context()
	require.NoError(t, s.CreateRoleTemplate(ctx, &platauth.RoleTemplate{
		ID: "custom", WorkspaceID: "ws-1", Name: "custom", Permissions: platauth.PermViewContent | platauth.PermReview,
	}))
	require.NoError(t, s.AddProjectMember(ctx, &platauth.ProjectMembership{ProjectID: "proj-2", UserID: "sam", RoleID: "custom", WorkspaceID: "ws-1"}))
	require.NoError(t, s.CreateGroup(ctx, &platauth.Group{ID: "team", WorkspaceID: "ws-1", Name: "team"}))
	require.NoError(t, s.AddGroupRoleBinding(ctx, &platauth.GroupRoleBinding{GroupID: "team", ProjectID: "proj-3", RoleID: "custom", WorkspaceID: "ws-1"}))

	tx, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `UPDATE role_templates SET permissions = $1 WHERE id = 'custom'`, int64(platauth.PermViewContent))
	require.NoError(t, err)
	answered := make(chan error, 1)
	var used []string
	go func() {
		_, err := s.UpdateRoleTemplate(ctx, "ws-1", "custom", func(rt *platauth.RoleTemplate, projects []string) error {
			used, rt.DisplayName = projects, "Readers"
			return nil
		})
		answered <- err
	}()
	waitsForALock(t, s)
	require.NoError(t, tx.Commit())
	require.NoError(t, <-answered)
	assert.ElementsMatch(t, []string{"proj-2", "proj-3"}, used)
	got, err := s.GetRoleTemplate(ctx, "ws-1", "custom")
	require.NoError(t, err)
	assert.Equal(t, platauth.PermViewContent, got.Permissions)
	assert.Equal(t, "Readers", got.DisplayName)

	refused := errors.New("refused")
	_, err = s.UpdateRoleTemplate(ctx, "ws-1", "custom", func(rt *platauth.RoleTemplate, _ []string) error {
		rt.DisplayName = "changed"
		return refused
	})
	require.ErrorIs(t, err, refused)
	got, err = s.GetRoleTemplate(ctx, "ws-1", "custom")
	require.NoError(t, err)
	assert.Equal(t, "Readers", got.DisplayName, "a refusal changes nothing")
	_, err = s.UpdateRoleTemplate(ctx, "ws-1", "none", func(*platauth.RoleTemplate, []string) error { return nil })
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// Roles, rules and overrides hold their permissions as bits, so a row written
// under a spelling that was retired since loads as before.
func TestStoredPermissions_OutliveTheirNames(t *testing.T) {
	s, _ := memberStore(t)
	ctx := t.Context()
	const memoryBit = 1 << 5 // manage_tm until it became manage_memory
	for _, insert := range []string{
		`INSERT INTO role_templates (id, workspace_id, name, permissions) VALUES ('old', 'ws-1', 'old', $1)`,
		`INSERT INTO deny_rules (id, workspace_id, subject_type, subject_id, denied_perms) VALUES ('old', 'ws-1', 'user', 'sam', $1)`,
		`INSERT INTO workspace_role_overrides (workspace_id, role, permissions) VALUES ('ws-1', 'viewer', $1)`,
	} {
		_, err := s.db.ExecContext(ctx, insert, memoryBit)
		require.NoError(t, err)
	}
	rt, err := s.GetRoleTemplate(ctx, "ws-1", "old")
	require.NoError(t, err)
	assert.Equal(t, []string{"manage_memory"}, rt.Permissions.Strings())
	rules, err := s.ListDenyRules(ctx, "ws-1")
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, platauth.PermManageMemory, rules[0].DeniedPerms)
	override, ok, err := s.GetWorkspaceRoleOverride(ctx, "ws-1", platauth.RoleViewer)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, platauth.PermManageMemory, override)
}
