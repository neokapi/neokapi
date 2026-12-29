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

func TestWorkspaceFate(t *testing.T) {
	for name, c := range map[string]struct {
		w    AccountWorkspace
		want WorkspaceFate
	}{
		"nobody else":            {AccountWorkspace{Owner: true}, FateDeleted},
		"another member":         {AccountWorkspace{Owner: true, OtherMembers: 1}, FateBlocks},
		"another owner":          {AccountWorkspace{Owner: true, OtherOwners: 1, OtherMembers: 2}, FateLeft},
		"a member and not owner": {AccountWorkspace{OtherOwners: 1, OtherMembers: 1}, FateLeft},
	} {
		assert.Equal(t, c.want, c.w.Fate(), name)
	}
}

// accountWorld has Ada, who is alone in one workspace, shares the second with
// another owner, and is a member of the third.
func accountWorld(t *testing.T) *PostgresAuthStore {
	t.Helper()
	s := newTestStore(t)
	ctx := t.Context()
	seedUser(t, s, "ada", "ada@fernwell.test")
	seedUser(t, s, "nils", "nils@fernwell.test")
	for id, roles := range map[string]map[string]platauth.Role{
		"alone":  {"ada": platauth.RoleOwner},
		"shared": {"ada": platauth.RoleOwner, "nils": platauth.RoleOwner},
		"other":  {"ada": platauth.RoleMember, "nils": platauth.RoleOwner},
	} {
		seedWorkspace(t, s, id, "at-"+id)
		for user, role := range roles {
			require.NoError(t, s.AddMember(ctx, id, user, role))
		}
		require.NoError(t, s.CreateAPIToken(ctx, &platauth.APIToken{ID: "t-" + id, UserID: "ada", WorkspaceID: id, Name: "ci"}, "hash-"+id))
	}
	require.NoError(t, s.CreateAPIToken(ctx, &platauth.APIToken{ID: "t-nils", UserID: "nils", WorkspaceID: "other", Name: "ci"}, "hash-nils"))
	for _, inv := range []*platauth.Invite{
		{ID: "by-ada", WorkspaceID: "shared", Email: "mia@fernwell.test", Code: "c1", CreatedBy: "ada"},
		{ID: "to-ada", WorkspaceID: "other", Email: "Ada@Fernwell.test", Code: "c2", CreatedBy: "nils"},
		{ID: "of-nils", WorkspaceID: "other", Email: "mia@fernwell.test", Code: "c3", CreatedBy: "nils"},
	} {
		inv.Role = platauth.RoleMember
		inv.ExpiresAt = time.Now().Add(time.Hour)
		require.NoError(t, s.CreateInvite(ctx, inv))
	}
	return s
}

func one[T any](t *testing.T, s *PostgresAuthStore, query string, args ...any) T {
	t.Helper()
	var v T
	require.NoError(t, s.db.QueryRowContext(t.Context(), query, args...).Scan(&v), query)
	return v
}

// The account stays until it is closed, and by then the person is out of every
// workspace.
func TestDeleteAccount(t *testing.T) {
	s := accountWorld(t)
	ctx := t.Context()
	_, err := s.StoreRefreshToken(ctx, "ada", "session", time.Now().Add(time.Hour))
	require.NoError(t, err)

	_, err = s.db.ExecContext(ctx, `UPDATE api_tokens SET expires_at = $1 WHERE id = 't-other'`, time.Now().Add(-time.Minute))
	require.NoError(t, err)
	list, err := s.AccountWorkspaces(ctx, "ada")
	require.NoError(t, err)
	fates := map[string]WorkspaceFate{}
	for _, w := range list {
		fates[w.ID] = w.Fate()
		assert.Equal(t, w.ID != "other", w.APIToken, "a token that still works in %s", w.ID)
	}
	assert.Equal(t, map[string]WorkspaceFate{"alone": FateDeleted, "shared": FateLeft, "other": FateLeft}, fates)

	require.NoError(t, s.EmptyAccount(ctx, "ada", []string{"alone"}))
	gone, err := s.WorkspaceDeleted(ctx, "alone")
	require.NoError(t, err)
	assert.True(t, gone)
	list, err = s.AccountWorkspaces(ctx, "ada")
	require.NoError(t, err)
	assert.Empty(t, list)
	assert.Equal(t, "t-nils", one[string](t, s, `SELECT string_agg(id, ',') FROM api_tokens`))
	assert.Equal(t, "of-nils", one[string](t, s, `SELECT string_agg(id, ',') FROM workspace_invites`))
	assert.Equal(t, 2, one[int](t, s, `SELECT count(*) FROM workspace_members WHERE user_id = 'nils'`))

	// The session goes on until the sign-in is gone.
	_, err = s.GetUser(ctx, "ada")
	require.NoError(t, err)
	assert.Equal(t, 1, one[int](t, s, `SELECT count(*) FROM refresh_tokens`))
	deleted, err := s.AccountDeleted(ctx, "ada")
	require.NoError(t, err)
	assert.False(t, deleted)
	d, err := s.NextAccountDeletion(ctx, time.Minute)
	require.NoError(t, err)
	assert.Nil(t, d, "the worker waits for the server")

	require.NoError(t, s.EmptyAccount(ctx, "ada", nil), "again, after the sign-in could not be deleted")
	require.NoError(t, s.CloseAccount(ctx, "ada"))
	_, err = s.GetUser(ctx, "ada")
	require.ErrorIs(t, err, sql.ErrNoRows)
	assert.Zero(t, one[int](t, s, `SELECT count(*) FROM refresh_tokens`))
	deleted, err = s.AccountDeleted(ctx, "ada")
	require.NoError(t, err)
	assert.True(t, deleted)
	require.ErrorIs(t, s.EmptyAccount(ctx, "ada", nil), sql.ErrNoRows, "a request after the account is gone")

	d, err = s.NextAccountDeletion(ctx, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.Equal(t, "ada@fernwell.test", d.Email)
	assert.Equal(t, []string{"other", "shared"}, d.WorkspaceIDs)
	assert.NotNil(t, d.ClosedAt)
	require.NoError(t, s.DropAccountDeletion(ctx, "ada"), "a closed one stays")
	require.NoError(t, s.RetryAccountDeletion(ctx, "ada", errors.New("no"), time.Minute))
	require.NoError(t, s.RepeatAccountDeletion(ctx, "ada", time.Minute))
	require.NoError(t, s.FinishAccountDeletion(ctx, "ada"))
	assert.Empty(t, one[string](t, s, `SELECT email FROM account_deletions`))
	require.ErrorIs(t, s.HoldAccountDeletion(ctx, "ada", time.Minute), ErrDeletionFinished)
	deleted, err = s.AccountDeleted(ctx, "ada")
	require.NoError(t, err)
	assert.True(t, deleted, "a finished deletion still has the id")

	seedUser(t, s, "ada-2", "ada@fernwell.test")
}

// Nothing changes when the workspaces are not the ones that the person saw.
func TestDeleteAccountWithOtherWorkspaces(t *testing.T) {
	for name, c := range map[string]struct {
		before func(t *testing.T, s *PostgresAuthStore)
		shown  []string
	}{
		"one that was not shown": {shown: nil},
		"one that is not theirs": {shown: []string{"alone", "shared"}},
		"one that got a member": {
			before: func(t *testing.T, s *PostgresAuthStore) {
				require.NoError(t, s.AddMember(t.Context(), "alone", "nils", platauth.RoleMember))
			},
			shown: []string{"alone"},
		},
		"one whose other owner left": {
			before: func(t *testing.T, s *PostgresAuthStore) {
				require.NoError(t, s.RemoveMember(t.Context(), "shared", "nils", []platauth.Role{platauth.RoleOwner}))
			},
			shown: []string{"alone"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := accountWorld(t)
			if c.before != nil {
				c.before(t, s)
			}
			require.ErrorIs(t, s.EmptyAccount(t.Context(), "ada", c.shown), ErrWorkspacesChanged)
			list, err := s.AccountWorkspaces(t.Context(), "ada")
			require.NoError(t, err)
			assert.Len(t, list, 3)
			assert.Zero(t, one[int](t, s, `SELECT count(*) FROM account_deletions`))
			assert.Equal(t, 4, one[int](t, s, `SELECT count(*) FROM api_tokens`))
		})
	}
}

// Two owners who delete their accounts at the same time do not leave a workspace
// without an owner.
func TestCloseAbandonedAccount(t *testing.T) {
	s := accountWorld(t)
	ctx := t.Context()
	_, err := s.db.ExecContext(ctx, `UPDATE users SET oidc_sub = 'sub-ada' WHERE id = 'ada'`)
	require.NoError(t, err)
	require.NoError(t, s.EmptyAccount(ctx, "ada", []string{"alone"}))
	require.NoError(t, s.CreateWorkspace(ctx, &platauth.Workspace{ID: "new", Name: "New", Slug: "at-new"}))
	require.NoError(t, s.AddMember(ctx, "new", "ada", platauth.RoleOwner))
	_, err = s.CloseAbandonedAccount(ctx, "ada")
	require.ErrorIs(t, err, ErrAccountInUse)
	assert.Equal(t, 1, one[int](t, s, `SELECT count(*) FROM workspaces WHERE id = 'new'`))
	assert.Equal(t, 1, one[int](t, s, `SELECT count(*) FROM users WHERE id = 'ada'`))

	require.NoError(t, s.DeleteWorkspace(ctx, "new", "ada"))
	subject, err := s.CloseAbandonedAccount(ctx, "ada")
	require.NoError(t, err)
	assert.Equal(t, "sub-ada", subject)
	assert.Zero(t, one[int](t, s, `SELECT count(*) FROM users WHERE id = 'ada'`))
	deleted, err := s.AccountDeleted(ctx, "ada")
	require.NoError(t, err)
	assert.True(t, deleted)
}

func TestTwoOwnersDeleteTheirAccounts(t *testing.T) {
	s := accountWorld(t)
	ctx := t.Context()
	seedUser(t, s, "mia", "mia@fernwell.test")
	require.NoError(t, s.AddMember(ctx, "shared", "mia", platauth.RoleMember))
	require.NoError(t, s.RemoveMember(ctx, "other", "ada", []platauth.Role{platauth.RoleMember}))
	done := make(chan error, 2)
	for user, shown := range map[string][]string{"ada": {"alone"}, "nils": {"other"}} {
		go func() { done <- s.EmptyAccount(ctx, user, shown) }()
	}
	first, second := <-done, <-done
	if first == nil {
		first, second = second, first
	}
	require.NoError(t, second)
	require.ErrorIs(t, first, ErrWorkspacesChanged)
	assert.Equal(t, 1, one[int](t, s, `SELECT count(*) FROM workspace_members WHERE workspace_id = 'shared' AND role = 'owner'`))
}
