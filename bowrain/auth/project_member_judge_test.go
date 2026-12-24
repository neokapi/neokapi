package auth

import (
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
					return s.RemoveProjectMember(ctx, "proj-1", "sam", within(translatesFrench))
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
			require.Eventually(t, func() bool {
				var waiting int
				err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
				return err == nil && waiting > 0
			}, 10*time.Second, 5*time.Millisecond, "the change waits for the membership")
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
		require.ErrorIs(t, s.RemoveProjectMember(t.Context(), "proj-1", "nobody", within(everything)), sql.ErrNoRows)
	})

	t.Run("a role that is gone grants nothing", func(t *testing.T) {
		s, _ := memberStore(t)
		_, err := s.db.ExecContext(t.Context(), `UPDATE project_members SET role_id = 'gone'`)
		require.NoError(t, err)
		require.NoError(t, s.RemoveProjectMember(t.Context(), "proj-1", "sam", within(platauth.ResolvedPermission{})))
	})

	for _, column := range []string{"languages", "coordinates"} {
		t.Run(column+" that do not parse are judged as all of them", func(t *testing.T) {
			s, _ := memberStore(t)
			_, err := s.db.ExecContext(t.Context(), `UPDATE project_members SET `+column+` = '{broken'`)
			require.NoError(t, err)
			narrow := translatesFrench
			narrow.Coordinates = platauth.CoordinateReach{{"brand": "acme"}}
			require.ErrorIs(t, s.RemoveProjectMember(t.Context(), "proj-1", "sam", within(narrow)), errHoldsMore)
			require.NoError(t, s.RemoveProjectMember(t.Context(), "proj-1", "sam", within(everything)),
				"whoever holds the whole project repairs the row")
		})
	}
}
