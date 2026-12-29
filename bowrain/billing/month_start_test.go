package billing

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lastMonthUsed gives a workspace a subscription and the credits of last month, all of
// them used. Nothing has asked for the credits of this month yet.
func lastMonthUsed(t *testing.T, store *PgBillingStore, sub *Subscription) {
	t.Helper()
	require.NoError(t, store.UpsertSubscription(t.Context(), sub))
	_, err := store.GrantTrialCredits(t.Context(), sub.WorkspaceID, 0)
	require.NoError(t, err)
	require.NoError(t, store.GrantCredits(t.Context(), sub.WorkspaceID, 1000, SourcePlan))
	require.NoError(t, store.DeductCredits(t.Context(), sub.WorkspaceID, 1000, "ai_translation", "last month"))
	agePlanAllocation(t, store, sub.WorkspaceID)
}

func TestMonthStart_FirstCheckOfAMonth(t *testing.T) {
	for _, tc := range []struct {
		name string
		sub  Subscription
		want int64
	}{
		{"team with two seats", Subscription{Plan: PlanTeam, Status: "active", SeatCount: 2, StripeSubscriptionID: "sub_1"}, 2 * TeamCreditsPerEditor},
		{"team with a payment that is due", Subscription{Plan: PlanTeam, Status: "past_due", SeatCount: 1, StripeSubscriptionID: "sub_1"}, 0},
		{"trial", Subscription{Plan: PlanTeam, Status: "trialing", SeatCount: 1}, 0},
		{"ended subscription", Subscription{Plan: PlanNone, Status: "canceled", SeatCount: 1}, 0},
		{"enterprise", Subscription{Plan: PlanEnterprise, Status: "active", SeatCount: 1}, UnlimitedCredits},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newCreditTestStore(t)
			tc.sub.WorkspaceID = "ws"
			lastMonthUsed(t, store, &tc.sub)

			for range 2 {
				balance, err := store.CheckCredits(t.Context(), "ws")
				require.NoError(t, err)
				assert.Equal(t, tc.want, balance)
			}
		})
	}
}

// A payment is due on the first day of a month. The workspace keeps the credits that
// it bought, and it gets those of the month after the payment.
func TestMonthStart_WhileAPaymentIsDue(t *testing.T) {
	store := newCreditTestStore(t)
	sub := &Subscription{WorkspaceID: "ws", Plan: PlanTeam, Status: "past_due", SeatCount: 2, StripeSubscriptionID: "sub_1"}
	lastMonthUsed(t, store, sub)
	grant(t, store, "ws", 5000, SourcePurchased)
	balance := func() int64 {
		t.Helper()
		b, err := store.CheckCredits(t.Context(), "ws")
		require.NoError(t, err)
		return b
	}

	assert.Equal(t, int64(5000), balance())
	require.NoError(t, store.DeductCredits(t.Context(), "ws", 700, "ai_translation", "job-1"))
	assert.Equal(t, int64(4300), balance())

	sub.Status = "active"
	require.NoError(t, store.UpsertSubscription(t.Context(), sub))
	for range 2 {
		assert.Equal(t, int64(4300+2*TeamCreditsPerEditor), balance())
	}
}

// A payment that is due in the middle of a month leaves the credits of that month as
// they are.
func TestMonthStart_PaymentDueInTheMonth(t *testing.T) {
	store := newCreditTestStore(t)
	sub := &Subscription{WorkspaceID: "ws", Plan: PlanTeam, Status: "active", SeatCount: 1, StripeSubscriptionID: "sub_1"}
	require.NoError(t, store.UpsertSubscription(t.Context(), sub))
	require.NoError(t, store.DeductCredits(t.Context(), "ws", 700, "ai_translation", "job-1"))

	sub.Status = "past_due"
	require.NoError(t, store.UpsertSubscription(t.Context(), sub))
	balance, err := store.CheckCredits(t.Context(), "ws")
	require.NoError(t, err)
	assert.Equal(t, int64(TeamCreditsPerEditor-700), balance)
}

// Work that started before midnight is charged after it, without another check. The
// new month pays for it, and the credits that the workspace bought stay.
func TestMonthStart_FirstChargeOfAMonth(t *testing.T) {
	store := newCreditTestStore(t)
	lastMonthUsed(t, store, &Subscription{
		WorkspaceID: "ws", Plan: PlanTeam, Status: "active", SeatCount: 2, StripeSubscriptionID: "sub_1",
	})
	grant(t, store, "ws", 5000, SourcePurchased)

	require.NoError(t, store.DeductCredits(t.Context(), "ws", 700, "ai_translation", "job-1"))

	alloc, err := store.GetCurrentAllocation(t.Context(), "ws")
	require.NoError(t, err)
	assert.Equal(t, int64(2*TeamCreditsPerEditor), alloc.CreditsTotal)
	assert.Equal(t, int64(700), alloc.CreditsUsed)
	balance, err := store.CheckCredits(t.Context(), "ws")
	require.NoError(t, err)
	assert.Equal(t, int64(2*TeamCreditsPerEditor-700+5000), balance)
}

// Workers and servers reach the new month together. The credits are there once.
func TestMonthStart_ManyAtOnce(t *testing.T) {
	store := newCreditTestStore(t)
	lastMonthUsed(t, store, &Subscription{
		WorkspaceID: "ws", Plan: PlanTeam, Status: "active", SeatCount: 2, StripeSubscriptionID: "sub_1",
	})

	const workers = 8
	balances, errs := make([]int64, workers), make([]error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Go(func() {
			<-start
			balances[i], errs[i] = store.CheckCredits(t.Context(), "ws")
		})
	}
	close(start)
	wg.Wait()
	for i := range workers {
		require.NoError(t, errs[i])
		assert.Equal(t, int64(2*TeamCreditsPerEditor), balances[i])
	}

	var allocations, grants int
	require.NoError(t, store.db.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM credit_allocations WHERE workspace_id = 'ws' AND source = 'plan' AND week_start = $1`,
		MonthStart(time.Now())).Scan(&allocations))
	assert.Equal(t, 1, allocations)
	require.NoError(t, store.db.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM credit_ledger l JOIN credit_allocations a ON a.id = l.allocation_id
		 WHERE l.workspace_id = 'ws' AND l.operation = 'grant' AND a.source = 'plan' AND a.week_start = $1`,
		MonthStart(time.Now())).Scan(&grants))
	assert.Equal(t, 1, grants)
}
