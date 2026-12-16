package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A GitHub account links to one person, keyed by its id; relinking replaces
// the person's own link, and unlinking frees the account for another.
func TestForgeAccounts(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	for _, id := range []string{"u-ada", "u-bob", "u-cy"} {
		require.NoError(t, s.CreateUser(ctx, &platauth.User{ID: id, Email: id + "@example.com", Name: id}))
	}
	var _ ForgeAccountStore = s

	got, err := s.ForgeAccountOf(ctx, "u-ada", ForgeGitHub)
	require.NoError(t, err)
	assert.Nil(t, got)

	require.NoError(t, s.LinkForgeAccount(ctx, ForgeAccount{UserID: "u-ada", Forge: ForgeGitHub, AccountID: 11, Login: "ada"}))
	require.NoError(t, s.LinkForgeAccount(ctx, ForgeAccount{UserID: "u-bob", Forge: ForgeGitHub, AccountID: 22, Login: "bob"}))
	require.ErrorIs(t, s.LinkForgeAccount(ctx, ForgeAccount{UserID: "u-cy", Forge: ForgeGitHub, AccountID: 11, Login: "ada"}),
		ErrForgeAccountLinked, "an account belongs to one person")

	// Relinking replaces the person's link, and a renamed login follows the id.
	require.NoError(t, s.LinkForgeAccount(ctx, ForgeAccount{UserID: "u-ada", Forge: ForgeGitHub, AccountID: 33, Login: "ada-new"}))
	byID, err := s.ForgeAccountByID(ctx, ForgeGitHub, 33)
	require.NoError(t, err)
	require.NotNil(t, byID)
	assert.Equal(t, "u-ada", byID.UserID)
	old, err := s.ForgeAccountByID(ctx, ForgeGitHub, 11)
	require.NoError(t, err)
	assert.Nil(t, old, "the replaced account is no longer linked")

	accounts, err := s.ForgeAccountsOf(ctx, ForgeGitHub, []string{"u-ada", "u-bob", "u-cy"})
	require.NoError(t, err)
	logins := map[string]string{}
	for _, a := range accounts {
		logins[a.UserID] = a.Login
	}
	assert.Equal(t, map[string]string{"u-ada": "ada-new", "u-bob": "bob"}, logins)

	removed, err := s.UnlinkForgeAccount(ctx, "u-bob", ForgeGitHub)
	require.NoError(t, err)
	assert.True(t, removed)
	removed, err = s.UnlinkForgeAccount(ctx, "u-bob", ForgeGitHub)
	require.NoError(t, err)
	assert.False(t, removed)
	require.NoError(t, s.LinkForgeAccount(ctx, ForgeAccount{UserID: "u-cy", Forge: ForgeGitHub, AccountID: 22, Login: "bob"}),
		"an unlinked account is free for another person")

}
