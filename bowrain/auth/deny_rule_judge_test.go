package auth

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A rule on a group and a person who joins it are judged one after the other,
// so neither of two changes made at the same time misses the other.
func TestDenyRules_AGroupAndItsRuleAreJudgedInTurn(t *testing.T) {
	may := []platauth.Role{platauth.RoleMember, platauth.RoleViewer}
	for _, tc := range []struct {
		name, first string
		second      func(ctx context.Context, s *PostgresAuthStore) error
	}{
		{
			"an owner joins first", `INSERT INTO group_members (group_id, user_id) VALUES ('team', 'ola')`,
			func(ctx context.Context, s *PostgresAuthStore) error {
				return s.CreateDenyRule(ctx, &platauth.DenyRule{
					WorkspaceID: "ws-1", SubjectType: platauth.DenySubjectGroup, SubjectID: "team", DeniedPerms: platauth.PermReview,
				}, may)
			},
		},
		{
			"the rule is made first", `INSERT INTO deny_rules (id, workspace_id, subject_type, subject_id, denied_perms) VALUES ('r', 'ws-1', 'group', 'team', 1)`,
			func(ctx context.Context, s *PostgresAuthStore) error {
				return s.AddGroupMember(ctx, "team", "ola", may)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := memberStore(t)
			ctx := t.Context()
			require.NoError(t, s.CreateUser(ctx, &platauth.User{ID: "ola", Email: "ola@example.com", Name: "Ola"}))
			require.NoError(t, s.AddMember(ctx, "ws-1", "ola", platauth.RoleOwner))
			require.NoError(t, s.CreateGroup(ctx, &platauth.Group{ID: "team", WorkspaceID: "ws-1", Name: "team"}))

			tx, err := s.db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(ctx, `SELECT id FROM groups WHERE id = 'team' FOR UPDATE`)
			require.NoError(t, err)
			_, err = tx.ExecContext(ctx, tc.first)
			require.NoError(t, err)
			answered := make(chan error, 1)
			go func() { answered <- tc.second(ctx, s) }()
			waitsForALock(t, s)
			require.NoError(t, tx.Commit())
			require.ErrorIs(t, <-answered, ErrOwnerOnly)

			rules, err := s.ListDenyRules(ctx, "ws-1")
			require.NoError(t, err)
			members, err := s.ListGroupMembers(ctx, "team")
			require.NoError(t, err)
			assert.Equal(t, 1, len(rules)+len(members), "only the first is made")
		})
	}
}
