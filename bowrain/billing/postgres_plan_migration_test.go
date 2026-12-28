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

// A workspace on Pro is on Team after the migration. Its status, its trial and its
// seats stay, and so do the rows of the other plans.
func TestMigration_ProIsTeam(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	_, err := db.ExecContext(ctx, `
		CREATE TABLE workspaces (id TEXT PRIMARY KEY, plan TEXT NOT NULL DEFAULT 'free');
		CREATE TABLE platform_config (key TEXT PRIMARY KEY, value JSONB NOT NULL)`)
	require.NoError(t, err)
	before := slices.DeleteFunc(slices.Clone(Migrations), func(m storage.Migration) bool { return m.Version >= 10 })
	require.NoError(t, storage.MigratePostgresNS(db, "billing_schema_migrations", before))

	ends := time.Now().UTC().AddDate(0, 0, 9).Truncate(time.Second)
	_, err = db.ExecContext(ctx, `
		INSERT INTO subscriptions (id, workspace_id, stripe_subscription_id, plan, status, trial_ends_at, current_period_start, current_period_end) VALUES
			('1', 'trialing', '',      'pro',        'trialing', $1,   NOW(), NOW()),
			('2', 'active',   'sub_2', 'pro',        'active',   NULL, NOW(), NOW()),
			('3', 'given',    '',      'pro',        'active',   NULL, NOW(), NOW()),
			('4', 'free',     '',      'free',       'active',   NULL, NOW(), NOW()),
			('5', 'large',    '',      'enterprise', 'active',   NULL, NOW(), NOW())`, ends)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
		INSERT INTO workspaces (id, plan) VALUES
			('trialing', 'pro'), ('active', 'pro'), ('given', 'pro'), ('free', 'free'), ('large', 'enterprise');
		INSERT INTO platform_config (key, value) VALUES
			('workspace.default_plan', '"pro"'), ('ai.provider', '"pro"')`)
	require.NoError(t, err)

	store, err := NewPgBillingStore(db)
	require.NoError(t, err)

	type state struct {
		plan   Plan
		cached string
		status string
	}
	want := map[string]state{
		"trialing": {PlanTeam, "team", "trialing"},
		"active":   {PlanTeam, "team", "active"},
		"given":    {PlanTeam, "team", "active"},
		"free":     {PlanNone, "free", "active"},
		"large":    {PlanEnterprise, "enterprise", "active"},
	}
	for ws, w := range want {
		sub, err := store.GetSubscription(ctx, ws)
		require.NoError(t, err)
		got := state{sub.Plan, workspacePlan(t, store, ws), sub.Status}
		assert.Equal(t, w, got, ws)
		assert.Equal(t, 1, sub.SeatCount, ws)
		if ws == "trialing" {
			require.NotNil(t, sub.TrialEndsAt)
			assert.WithinDuration(t, ends, *sub.TrialEndsAt, time.Second, "the trial ends on the same day")
		} else {
			assert.Nil(t, sub.TrialEndsAt, ws)
		}
	}
	settings := map[string]string{}
	rows, err := db.QueryContext(ctx, `SELECT key, value #>> '{}' FROM platform_config`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var key, value string
		require.NoError(t, rows.Scan(&key, &value))
		settings[key] = value
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]string{"workspace.default_plan": "team", "ai.provider": "pro"}, settings)
}

// The revenue is what the workspaces pay in Stripe in a month. A trial and a plan
// from an administrator are no revenue.
func TestPlatformMetrics_Revenue(t *testing.T) {
	store := newTrialTestStore(t)
	for _, sub := range []*Subscription{
		{WorkspaceID: "seven", Plan: PlanTeam, Status: "active", SeatCount: 7, StripeSubscriptionID: "sub_1"},
		{WorkspaceID: "one", Plan: PlanTeam, Status: "active", SeatCount: 1, StripeSubscriptionID: "sub_2"},
		{WorkspaceID: "trial", Plan: PlanTeam, Status: "trialing", SeatCount: 1},
		{WorkspaceID: "given", Plan: PlanTeam, Status: "active", SeatCount: 3},
		{WorkspaceID: "free", Plan: PlanNone, Status: "active", SeatCount: 1},
		{WorkspaceID: "large", Plan: PlanEnterprise, Status: "active", SeatCount: 1},
	} {
		require.NoError(t, store.UpsertSubscription(t.Context(), sub))
	}

	metrics, err := store.GetPlatformMetrics(t.Context())
	require.NoError(t, err)
	assert.InDelta(t, 160.0, metrics.MRR, 0.001)
}

// A subscription from before the planned number of seats has none, until the next
// update from Stripe.
func TestMigration_PlannedSeats(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	before := slices.DeleteFunc(slices.Clone(Migrations), func(m storage.Migration) bool { return m.Version >= 12 })
	require.NoError(t, storage.MigratePostgresNS(db, "billing_schema_migrations", before))
	_, err := db.ExecContext(ctx, `
		INSERT INTO subscriptions (id, workspace_id, stripe_subscription_id, plan, status, seat_count, current_period_start, current_period_end)
			VALUES ('1', 'acme', 'sub_1', 'team', 'active', 4, NOW(), NOW())`)
	require.NoError(t, err)

	store, err := NewPgBillingStore(db)
	require.NoError(t, err)
	sub, err := store.GetSubscription(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, 4, sub.SeatCount)
	assert.Zero(t, sub.PlannedSeats)

	require.NoError(t, store.SetPlannedSeats(ctx, "acme", 2))
	listed, err := store.ListSubscriptions(ctx, 10, 0)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, 4, listed[0].SeatCount)
	assert.Equal(t, 2, listed[0].PlannedSeats)
}
