package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

func TestInternalAccountMark(t *testing.T) {
	s, err := NewAuthStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	for _, id := range []string{"u-1", "u-2"} {
		require.NoError(t, s.CreateUser(ctx, &platauth.User{ID: id, Email: id + "@example.com"}))
	}
	mark := func(id string, internal bool) bool {
		t.Helper()
		changed, err := s.MarkInternalAccount(ctx, id, internal)
		require.NoError(t, err)
		return changed
	}
	marked := func() map[string]bool {
		t.Helper()
		got, err := s.InternalAccounts(ctx, []string{"u-1", "u-2", "u-gone"})
		require.NoError(t, err)
		return got
	}

	assert.Empty(t, marked(), "a new account has no mark")
	assert.False(t, mark("u-1", false))
	assert.True(t, mark("u-1", true))
	assert.False(t, mark("u-1", true), "it has the mark already")
	assert.False(t, mark("u-gone", true))
	assert.Equal(t, map[string]bool{"u-1": true}, marked())
	assert.True(t, mark("u-1", false))
	assert.Empty(t, marked())
}
