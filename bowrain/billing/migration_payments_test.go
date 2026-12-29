package billing

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// Before version 16 every plan had its credits for each calendar month. The credits of a
// subscription in Stripe move to its paid period, and every other workspace keeps what
// it has and the calendar.
func TestMigration_CreditsWithEachPayment(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	at := slices.IndexFunc(Migrations, func(m storage.Migration) bool { return m.Version == 16 })
	require.Positive(t, at)
	require.NoError(t, storage.MigratePostgresNS(db, "billing_schema_migrations", Migrations[:at]))

	start := MonthStart(time.Now()).AddDate(0, 0, 4).Add(9 * time.Hour)
	end := start.AddDate(0, 1, 0)
	const none = -1
	workspaces := map[string]struct {
		plan, status, stripe string
		// month, trial and pack are what is left of the credits of each kind.
		month, trial, pack int64
	}{
		"team-given":          {plan: "team", status: "active", month: 2_100_000, trial: none, pack: none},
		"team-given-used-up":  {plan: "team", status: "active", month: -500, trial: 100, pack: none},
		"team-given-new":      {plan: "team", status: "active", month: none, trial: 0, pack: none},
		"enterprise":          {plan: "enterprise", status: "active", month: UnlimitedCredits - 700, trial: none, pack: 5000},
		"trial":               {plan: "team", status: "trialing", month: none, trial: 430_000, pack: none},
		"ended":               {plan: "none", status: "canceled", month: none, trial: 7, pack: 5000},
		"no-record":           {month: none, trial: 500_000, pack: none},
		"paying":              {plan: "team", status: "active", stripe: "sub_paying", month: 1_234_567, trial: 5, pack: 5000},
		"payment-due":         {plan: "team", status: "past_due", stripe: "sub_due", month: 800, trial: none, pack: none},
		"enterprise-and-paid": {plan: "enterprise", status: "active", stripe: "sub_ent", month: UnlimitedCredits, trial: none, pack: none},
	}
	insert := func(ws, source string, left int64, from, to time.Time) {
		if left == none {
			return
		}
		_, err := db.ExecContext(ctx, `INSERT INTO credit_allocations (id, workspace_id, credits_total, credits_used, week_start, week_end, source)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, ws+source, ws, left+1000, 1000, from, to, source)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO credit_ledger (workspace_id, allocation_id, amount, balance_after, operation)
			VALUES ($1, $2, $3, $3, 'grant')`, ws, ws+source, left+1000)
		require.NoError(t, err)
	}
	now := time.Now()
	before := map[string]int64{}
	for ws, w := range workspaces {
		if w.plan != "" {
			_, err := db.ExecContext(ctx, `INSERT INTO subscriptions
				(id, workspace_id, stripe_customer_id, stripe_subscription_id, plan, status, seat_count, current_period_start, current_period_end)
				VALUES ($1, $1, $2, $2, $3, $4, 1, $5, $6)`, ws, w.stripe, w.plan, w.status, start, end)
			require.NoError(t, err)
		}
		insert(ws, SourcePlan, w.month, MonthStart(now), MonthEnd(now))
		insert(ws, SourceTrial, w.trial, nonExpiringPeriodStart, nonExpiringPeriodEnd)
		insert(ws, SourcePurchased, w.pack, nonExpiringPeriodStart, nonExpiringPeriodEnd)
		// The credits of last month do not count, before or after.
		insert(ws+"-last-month", SourcePlan, 77, MonthStart(now).AddDate(0, -1, 0), MonthStart(now))
		// What the version before counted.
		var left int64
		require.NoError(t, db.QueryRowContext(ctx, `SELECT COALESCE(SUM(credits_total - credits_used), 0) FROM credit_allocations
			WHERE workspace_id = $1 AND (source <> 'plan' OR week_start = $2)`, ws, MonthStart(now)).Scan(&left))
		before[ws] = left
	}

	store, err := NewPgBillingStore(db)
	require.NoError(t, err)
	balance := func(ws string) int64 {
		t.Helper()
		b, err := store.CheckCredits(ctx, ws)
		require.NoError(t, err, ws)
		return b
	}
	for ws, w := range workspaces {
		want := before[ws]
		if ws == "team-given-new" {
			want += TeamCreditsPerEditor // the first use of the month
		}
		assert.Equal(t, want, balance(ws), ws)
		if w.month == none {
			continue
		}
		alloc, err := store.GetCurrentAllocation(ctx, ws)
		require.NoError(t, err, ws)
		assert.Equal(t, int64(1000), alloc.CreditsUsed, ws)
		source, from, to := SourcePlan, MonthStart(now), MonthEnd(now)
		switch ws {
		case "paying":
			source, from, to = SourcePayment, start, end
		case "payment-due":
			source, from, to = SourcePayment, start.AddDate(0, -1, 0), start
		}
		assert.Equal(t, source, alloc.Source, ws)
		assert.True(t, from.Equal(alloc.PeriodStart) && to.Equal(alloc.PeriodEnd), "%s: %s to %s", ws, alloc.PeriodStart, alloc.PeriodEnd)
	}

	// The credits of the paid period are there, so its invoice adds none, and the payment
	// that is due gives the credits of its period.
	pay := func(ws, sub string, from, to time.Time) bool {
		granted, err := store.GrantPaidCredits(ctx, PaidCredits{
			InvoiceID: "in_" + ws + from.String(), WorkspaceID: ws, SubscriptionID: sub, From: from, Until: to, Period: TeamCreditsPerEditor,
		})
		require.NoError(t, err)
		return granted
	}
	assert.False(t, pay("paying", "sub_paying", start, end))
	assert.Equal(t, before["paying"], balance("paying"))
	assert.True(t, pay("paying", "sub_paying", end, end.AddDate(0, 1, 0)))
	assert.Equal(t, int64(TeamCreditsPerEditor+5+5000), balance("paying"))
	assert.True(t, pay("payment-due", "sub_due", start, end))
	assert.Equal(t, int64(TeamCreditsPerEditor), balance("payment-due"))

	// A plan that was given has the credits of the next month as before.
	agePlanAllocation(t, store, "team-given")
	assert.Equal(t, int64(TeamCreditsPerEditor), balance("team-given"))
	agePlanAllocation(t, store, "enterprise")
	assert.Equal(t, UnlimitedCredits+5000, balance("enterprise"))
}
