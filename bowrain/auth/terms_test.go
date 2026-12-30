package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

func TestAcceptedTerms(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	for _, id := range []string{"u-ada", "u-ola"} {
		require.NoError(t, s.CreateUser(ctx, &platauth.User{ID: id, Email: id + "@example.com"}))
	}
	last := func(user string) *TermsAcceptance {
		t.Helper()
		a, err := s.AcceptedTerms(ctx, user)
		require.NoError(t, err)
		return a
	}
	assert.Nil(t, last("u-ada"))

	require.NoError(t, s.AcceptTerms(ctx, "u-ada", "1 May 2026"))
	first := last("u-ada")
	require.NotNil(t, first)
	assert.Equal(t, "1 May 2026", first.Version)
	require.NoError(t, s.AcceptTerms(ctx, "u-ada", "1 May 2026"))
	assert.Equal(t, first, last("u-ada"), "the first time stays")

	require.NoError(t, s.AcceptTerms(ctx, "u-ada", "2 June 2026"))
	assert.Equal(t, "2 June 2026", last("u-ada").Version)
	assert.Nil(t, last("u-ola"))

	require.Error(t, s.AcceptTerms(ctx, "nobody", "1 May 2026"))
}
