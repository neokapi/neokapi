package billing

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// usedTokens is what the usage records of every workspace have.
type usedTokens struct {
	tokens   int64
	ownLimit bool
	err      error
}

func (u usedTokens) CreditTokens(context.Context, string) (int64, bool, error) {
	return u.tokens, u.ownLimit, u.err
}

// The balance of a trial is at most what its monthly limit leaves. Here nothing was
// charged, so the credits alone would let the work go on.
func TestTrialLimit(t *testing.T) {
	const bought = 500_000
	for _, tc := range []struct {
		name   string
		status string
		usage  usedTokens
		bought int64
		want   int64
	}{
		{name: "below the limit", status: "trialing", usage: usedTokens{tokens: 50_000}, want: FreeTrialGrantCredits},
		{name: "near the limit", status: "trialing", usage: usedTokens{tokens: TrialMonthlyTokens - 10_000}, want: 10_000},
		{name: "at the limit", status: "trialing", usage: usedTokens{tokens: TrialMonthlyTokens}, want: 0},
		{name: "past the limit", status: "trialing", usage: usedTokens{tokens: TrialMonthlyTokens + 5_000}, want: -5_000},
		{name: "bought credits come on top", status: "trialing", usage: usedTokens{tokens: TrialMonthlyTokens}, bought: bought, want: bought},
		{name: "a limit of its own", status: "trialing", usage: usedTokens{tokens: 9_000_000, ownLimit: true}, want: FreeTrialGrantCredits},
		{name: "a paid plan", status: "active", usage: usedTokens{tokens: 9_000_000}, want: TeamCreditsPerEditor + FreeTrialGrantCredits},
		{name: "usage that cannot be read", status: "trialing", usage: usedTokens{err: errors.New("no connection")}, want: FreeTrialGrantCredits},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := reservationStore(t, "ws", FreeTrialGrantCredits)
			store.LimitTrials(tc.usage)
			require.NoError(t, store.UpsertSubscription(t.Context(), &Subscription{WorkspaceID: "ws", Plan: PlanTeam, Status: tc.status, SeatCount: 1}))
			if tc.bought > 0 {
				grant(t, store, "ws", tc.bought, SourcePurchased)
			}

			balance, err := store.CheckCredits(t.Context(), "ws")
			require.NoError(t, err)
			assert.Equal(t, tc.want, balance)

			_, left, outcome, err := store.ReserveWithin(t.Context(), "ws", "job", 1_000, 0)
			require.NoError(t, err)
			if tc.want <= 0 {
				assert.Equal(t, CreditsUsedUp, outcome)
				return
			}
			assert.Equal(t, CreditsReserved, outcome)
			assert.Equal(t, tc.want, left)
		})
	}
}

// Jobs that run at once share what the limit leaves, as they share credits.
func TestTrialLimit_JobsAtOnce(t *testing.T) {
	store := reservationStore(t, "ws", FreeTrialGrantCredits)
	store.LimitTrials(usedTokens{tokens: TrialMonthlyTokens - 1_000})
	require.NoError(t, store.UpsertSubscription(t.Context(), &Subscription{WorkspaceID: "ws", Plan: PlanTeam, Status: "trialing", SeatCount: 1}))

	_, outcome, err := store.ReserveCredits(t.Context(), "ws", "job-1", 3_000)
	require.NoError(t, err)
	assert.Equal(t, CreditsReserved, outcome)
	_, outcome, err = store.ReserveCredits(t.Context(), "ws", "job-2", 3_000)
	require.NoError(t, err)
	assert.Equal(t, CreditsHeld, outcome)
}

// A trial without any allocation has the limit too, and is not free of limits.
func TestTrialLimit_WithoutAnAllocation(t *testing.T) {
	store, err := NewPgBillingStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	require.NoError(t, store.UpsertSubscription(t.Context(), &Subscription{WorkspaceID: "ws", Plan: PlanTeam, Status: "trialing", SeatCount: 1}))
	_, err = store.CheckCredits(t.Context(), "ws")
	require.ErrorIs(t, err, errNoAllocation)

	store.LimitTrials(usedTokens{tokens: TrialMonthlyTokens})
	balance, err := store.CheckCredits(t.Context(), "ws")
	require.NoError(t, err)
	assert.Zero(t, balance)
	_, outcome, err := store.ReserveCredits(t.Context(), "ws", "job", 1_000)
	require.NoError(t, err)
	assert.Equal(t, CreditsUsedUp, outcome)
}

// The answer agrees with the credits themselves: it is true where work without
// credits stops, and false where it goes on.
func TestLimitedByCredits(t *testing.T) {
	store, err := NewPgBillingStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	store.LimitTrials(usedTokens{})
	team := func(status string) *Subscription { return &Subscription{Plan: PlanTeam, Status: status, SeatCount: 1} }
	for _, tc := range []struct {
		name    string
		sub     *Subscription
		credits int64
		want    bool
	}{
		{name: "no plan"},
		{name: "a trial", sub: team("trialing"), credits: 1, want: true},
		{name: "a trial without credits", sub: team("trialing"), want: true},
		{name: "a paid plan", sub: team("active"), credits: 1, want: true},
		{name: "enterprise", sub: &Subscription{Plan: PlanEnterprise, Status: "active", SeatCount: 1}, credits: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.sub != nil {
				tc.sub.WorkspaceID = tc.name
				require.NoError(t, store.UpsertSubscription(t.Context(), tc.sub))
			}
			if tc.credits > 0 {
				grant(t, store, tc.name, tc.credits, SourcePurchased)
			}
			limited, err := store.LimitedByCredits(t.Context(), tc.name)
			require.NoError(t, err)
			assert.Equal(t, tc.want, limited)
		})
	}
}
