package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// The question returns once: the first sign-in shows it, one later sign-in may
// show it again, and no other one does.
func TestUsageDataIsAskedInAtMostTwoSignIns(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	require.NoError(t, s.CreateUser(ctx, &platauth.User{ID: "u-ada", Email: "ada@example.com", Name: "Ada"}))

	mayAsk := func(session string) bool {
		t.Helper()
		u, err := s.UsageDataOf(ctx, "u-ada")
		require.NoError(t, err)
		assert.Nil(t, u.Allowed)
		return u.MayAsk(session)
	}
	ask := func(session string) bool {
		t.Helper()
		shown, err := s.AskUsageData(ctx, "u-ada", session)
		require.NoError(t, err)
		return shown
	}

	for _, step := range []struct {
		session string
		want    bool
	}{
		{"s-1", true},
		{"s-1", false},
		{"s-2", true},
		{"s-2", false},
		{"s-1", false},
		{"s-3", false},
	} {
		assert.Equal(t, step.want, mayAsk(step.session), "before %s", step.session)
		assert.Equal(t, step.want, ask(step.session), "in %s", step.session)
	}
}

// An answer ends the question. A later one replaces it, and only a yes allows
// the events of the person.
func TestUsageDataAnswer(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	for _, id := range []string{"u-ada", "u-ben"} {
		require.NoError(t, s.CreateUser(ctx, &platauth.User{ID: id, Email: id + "@example.com", Name: id}))
	}
	allowed := UsageDataConsent(s)

	yes, err := allowed(ctx, "u-ada")
	require.NoError(t, err)
	assert.False(t, yes, "no answer is no yes")

	for _, answer := range []bool{false, true, false} {
		require.NoError(t, s.AnswerUsageData(ctx, "u-ada", answer))
		u, err := s.UsageDataOf(ctx, "u-ada")
		require.NoError(t, err)
		require.NotNil(t, u.Allowed)
		assert.Equal(t, answer, *u.Allowed)
		assert.NotNil(t, u.AnsweredAt)
		assert.False(t, u.MayAsk("another sign-in"))
		shown, err := s.AskUsageData(ctx, "u-ada", "another sign-in")
		require.NoError(t, err)
		assert.False(t, shown)

		yes, err = allowed(ctx, "u-ada")
		require.NoError(t, err)
		assert.Equal(t, answer, yes)
	}

	yes, err = allowed(ctx, "u-ben")
	require.NoError(t, err)
	assert.False(t, yes, "one person's answer is not another's")
}
