package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/platformconfig"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Payment is open, so a trial ends at its date.
func newTrialTestStore(t *testing.T) *PgBillingStore {
	t.Helper()
	store := newClosedStore(t)
	setting(t, store, platformconfig.KeyPaymentOpen, true)
	return store
}

// newClosedStore is newTrialTestStore on a server that takes no payment.
func newClosedStore(t *testing.T) *PgBillingStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	// ExpireTrials keeps workspaces.plan in step with the downgrade in the same
	// statement (see its doc). That table is owned by the auth package and exists
	// alongside the billing tables in every real deployment; create a minimal
	// stand-in so these unit tests exercise the real cross-table SQL.
	_, err := db.ExecContext(context.Background(),
		`CREATE TABLE IF NOT EXISTS workspaces (id TEXT PRIMARY KEY, plan TEXT NOT NULL DEFAULT 'free')`)
	require.NoError(t, err)
	_, err = platformconfig.NewStore(db)
	require.NoError(t, err)
	store, err := NewPgBillingStore(db)
	require.NoError(t, err)
	return store
}

// setting writes one platform setting.
func setting(t *testing.T, store *PgBillingStore, key string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	require.NoError(t, platformconfig.Write(t.Context(), store.db, key, raw, "test"))
}

// startTrial starts the trial of a workspace that a new account creates.
func startTrial(t *testing.T, store *PgBillingStore, workspaceID string) {
	t.Helper()
	require.True(t, startsTrial(t.Context(), store, "owner of "+workspaceID, workspaceID, NewTrial("", 0), nil))
}

// seedWorkspace inserts a workspace cache row so ExpireTrials's plan-cache sync
// has something to update.
func seedWorkspace(t *testing.T, store *PgBillingStore, id, plan string) {
	t.Helper()
	_, err := store.db.ExecContext(context.Background(),
		`INSERT INTO workspaces (id, plan) VALUES ($1, $2)
		 ON CONFLICT (id) DO UPDATE SET plan = EXCLUDED.plan`, id, plan)
	require.NoError(t, err)
}

// workspacePlan reads back the cached plan for assertions.
func workspacePlan(t *testing.T, store *PgBillingStore, id string) string {
	t.Helper()
	var plan string
	require.NoError(t, store.db.QueryRowContext(context.Background(),
		`SELECT plan FROM workspaces WHERE id = $1`, id).Scan(&plan))
	return plan
}

// A trial has a deadline, which the sweeper acts on.
func TestStartTrial_WritesDeadline(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()

	startTrial(t, store, "ws-1")

	sub, err := store.GetSubscription(ctx, "ws-1")
	require.NoError(t, err)
	assert.Equal(t, PlanTeam, sub.Plan)
	assert.Equal(t, "trialing", sub.Status)
	require.NotNil(t, sub.TrialEndsAt, "a trial without an end date never ends")
	assert.WithinDuration(t, time.Now().UTC().AddDate(0, 0, DefaultTrialDays), *sub.TrialEndsAt, time.Minute)
}

// Verify that multiple workspaces can receive trials without Stripe customer
// IDs. The partial unique index must allow multiple empty customer IDs.
func TestStartTrial_TwoWorkspacesBothGetTrials(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()

	startTrial(t, store, "ws-1")
	startTrial(t, store, "ws-2")

	for _, ws := range []string{"ws-1", "ws-2"} {
		sub, err := store.GetSubscription(ctx, ws)
		require.NoError(t, err, "workspace %s got no subscription row", ws)
		assert.Equal(t, "trialing", sub.Status)
		assert.Empty(t, sub.StripeCustomerID, "a local trial has no Stripe customer")
	}
}

// The sweep downgrades trials that are due and leaves live ones alone.
func TestExpireTrials_OnlyDueTrials(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()

	past := time.Now().UTC().Add(-time.Hour)
	future := time.Now().UTC().Add(72 * time.Hour)
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "ws-expired", Plan: PlanTeam, Status: "trialing", SeatCount: 1, TrialEndsAt: &past,
	}))
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "ws-live", Plan: PlanTeam, Status: "trialing", SeatCount: 1, TrialEndsAt: &future,
	}))
	// A paying customer is not a trial and must never be swept, even though
	// its plan matches.
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "ws-paid", Plan: PlanTeam, Status: "active", SeatCount: 1,
		StripeCustomerID: "cus_paid", StripeSubscriptionID: "sub_paid",
	}))

	expired, err := store.ExpireTrials(ctx, time.Now().UTC(), 100)
	require.NoError(t, err)
	require.Len(t, expired, 1)
	assert.Equal(t, "ws-expired", expired[0].WorkspaceID)

	got, err := store.GetSubscription(ctx, "ws-expired")
	require.NoError(t, err)
	assert.Equal(t, PlanNone, got.Plan)
	assert.Equal(t, "active", got.Status)
	require.NotNil(t, got.TrialEndsAt, "the record keeps the date, which is the reason for the read-only state")
	assert.WithinDuration(t, past, *got.TrialEndsAt, time.Second)

	live, err := store.GetSubscription(ctx, "ws-live")
	require.NoError(t, err)
	assert.Equal(t, PlanTeam, live.Plan)
	assert.Equal(t, "trialing", live.Status)

	paid, err := store.GetSubscription(ctx, "ws-paid")
	require.NoError(t, err)
	assert.Equal(t, PlanTeam, paid.Plan)
	assert.Equal(t, "active", paid.Status)
}

// A second sweep finds nothing: the downgrade is a state transition, so it must
// not re-fire (which would re-record trial_expired events forever).
func TestExpireTrials_IsIdempotent(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()

	past := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "ws-1", Plan: PlanTeam, Status: "trialing", SeatCount: 1, TrialEndsAt: &past,
	}))

	first, err := store.ExpireTrials(ctx, time.Now().UTC(), 100)
	require.NoError(t, err)
	require.Len(t, first, 1)

	second, err := store.ExpireTrials(ctx, time.Now().UTC(), 100)
	require.NoError(t, err)
	assert.Empty(t, second, "an already-downgraded trial must not be swept twice")
}

// A trial that converts to a paid subscription is no longer a trial: the checkout
// webhook's write clears the deadline, so the sweeper cannot later downgrade a
// paying customer.
func TestExpireTrials_ConvertedTrialIsNotSwept(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()

	startTrial(t, store, "ws-1")

	// What handleCheckoutCompleted writes on conversion.
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "ws-1", Plan: PlanTeam, Status: "active", SeatCount: 3,
		StripeCustomerID: "cus_1", StripeSubscriptionID: "sub_1",
	}))

	sub, err := store.GetSubscription(ctx, "ws-1")
	require.NoError(t, err)
	require.Nil(t, sub.TrialEndsAt, "conversion must clear the trial deadline")

	// Even sweeping far in the future finds nothing.
	expired, err := store.ExpireTrials(ctx, time.Now().UTC().AddDate(1, 0, 0), 100)
	require.NoError(t, err)
	assert.Empty(t, expired)
}

// The sweep downgrades the workspace's cached plan (so authorization and the
// monthly-credit grant stop treating it as Team) and records the audit event.
func TestTrialSweeper_SyncsPlanAndRecordsEvent(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()

	seedWorkspace(t, store, "ws-1", string(PlanTeam))
	past := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "ws-1", Plan: PlanTeam, Status: "trialing", SeatCount: 1, TrialEndsAt: &past,
	}))

	NewTrialSweeper(store, time.Hour).sweep(ctx)

	// The plan cache — what the hot path actually reads — must be Free now, or
	// the workspace keeps Team limits (and, once no longer trialing, would draw
	// the Team monthly allowance) for nothing.
	assert.Equal(t, string(PlanNone), workspacePlan(t, store, "ws-1"))

	events, err := store.ListBillingEvents(ctx, 10, 0, "trial_expired")
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, "ws-1", events[0].WorkspaceID)
}

// The cache downgrade is atomic with the subscription downgrade: ExpireTrials
// updates both in one statement, so a workspace can never be left on the Team
// plan cache (and Team limits) after its trial has ended.
func TestExpireTrials_UpdatesPlanCacheAtomically(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()

	seedWorkspace(t, store, "ws-1", string(PlanTeam))
	past := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "ws-1", Plan: PlanTeam, Status: "trialing", SeatCount: 1, TrialEndsAt: &past,
	}))

	expired, err := store.ExpireTrials(ctx, time.Now().UTC(), 100)
	require.NoError(t, err)
	require.Len(t, expired, 1)

	sub, err := store.GetSubscription(ctx, "ws-1")
	require.NoError(t, err)
	assert.Equal(t, PlanNone, sub.Plan)
	assert.Equal(t, string(PlanNone), workspacePlan(t, store, "ws-1"), "the plan cache must fall to Free with the subscription")
}

// Run sweeps once at startup rather than waiting a full interval, so a worker
// that was down across a trial boundary catches up on boot.
func TestTrialSweeper_SweepsOnStartup(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()

	past := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "ws-1", Plan: PlanTeam, Status: "trialing", SeatCount: 1, TrialEndsAt: &past,
	}))

	// An interval far longer than the test: only the startup sweep can fire.
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	err := NewTrialSweeper(store, time.Hour).Run(runCtx)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	sub, err := store.GetSubscription(ctx, "ws-1")
	require.NoError(t, err)
	assert.Equal(t, PlanNone, sub.Plan)
}

// A row can have a plan that no longer exists. Its trial ends as every other does,
// and the workspace moves to Free.
func TestTrialSweeper_EndsATrialOfAPlanThatIsGone(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()
	seedWorkspace(t, store, "ws-1", "pro")
	past := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "ws-1", Plan: "pro", Status: "trialing", SeatCount: 1, TrialEndsAt: &past,
	}))
	_, err := store.ExpireTrials(ctx, time.Now().UTC(), 100)
	require.NoError(t, err)

	sub, err := store.GetSubscription(ctx, "ws-1")
	require.NoError(t, err)
	assert.Equal(t, PlanNone, sub.Plan)
	assert.Equal(t, "free", workspacePlan(t, store, "ws-1"))
}

// The default plan of new workspaces is a stored setting too.
func TestStartTrial_OfAPlanThatIsGone(t *testing.T) {
	store := newTrialTestStore(t)
	require.True(t, startsTrial(t.Context(), store, "u-1", "ws-1", NewTrial("pro", 14), nil))
	sub, err := store.GetSubscription(t.Context(), "ws-1")
	require.NoError(t, err)
	assert.Equal(t, DefaultTrialPlan, sub.Plan)
}

// credits returns the balance of a workspace, which must have one.
func credits(t *testing.T, store *PgBillingStore, workspaceID string) int64 {
	t.Helper()
	left, err := store.CheckCredits(t.Context(), workspaceID)
	require.NoError(t, err, "without a balance, the AI work of %s would have no limit", workspaceID)
	return left
}

// An account has one trial, with the one-time credits. Its next workspace starts
// on Free without credits, also when it is created at the same moment as the first
// one.
func TestStartTrial_OnceForAnAccount(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()

	var wg sync.WaitGroup
	started := make([]bool, 6)
	for i := range started {
		wg.Go(func() {
			started[i] = startsTrial(ctx, store, "kari", fmt.Sprintf("ws-%d", i), NewTrial("", 0), nil)
		})
	}
	wg.Wait()

	trials := 0
	for i, ok := range started {
		_, err := store.GetSubscription(ctx, fmt.Sprintf("ws-%d", i))
		if ok {
			trials++
			require.NoError(t, err)
			assert.Equal(t, int64(FreeTrialGrantCredits), credits(t, store, fmt.Sprintf("ws-%d", i)))
			continue
		}
		require.ErrorIs(t, err, sql.ErrNoRows, "a workspace without a trial has no subscription")
		assert.Zero(t, credits(t, store, fmt.Sprintf("ws-%d", i)))
	}
	assert.Equal(t, 1, trials)
	assert.False(t, startsTrial(ctx, store, "kari", "later", NewTrial("", 0), nil))
	assert.Zero(t, credits(t, store, "later"))
	assert.True(t, startsTrial(ctx, store, "ola", "olas", NewTrial("", 0), nil), "another account has its own trial")
	assert.Equal(t, int64(FreeTrialGrantCredits), credits(t, store, "olas"))

	events, err := store.ListBillingEvents(ctx, 10, 0, "trial_credits_granted")
	require.NoError(t, err)
	assert.Len(t, events, 2, "one for each account")
	from, to := ledgerWindow()
	entries, err := store.GetLedger(ctx, "later", from, to)
	require.NoError(t, err)
	assert.Empty(t, entries, "no credits, so no entry")
}

// The trial and its credits are written together. When the credits cannot be
// written, the account keeps both for the next attempt.
func TestStartTrial_WithItsCreditsOrNotAtAll(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()
	_, err := store.db.ExecContext(ctx, `ALTER TABLE credit_ledger RENAME TO credit_ledger_hidden`)
	require.NoError(t, err)

	require.False(t, startsTrial(ctx, store, "kari", "ws-1", NewTrial("", 0), nil))

	_, err = store.db.ExecContext(ctx, `ALTER TABLE credit_ledger_hidden RENAME TO credit_ledger`)
	require.NoError(t, err)
	has, err := store.HasTrialCredits(ctx, "ws-1")
	require.NoError(t, err)
	assert.False(t, has)
	require.True(t, startsTrial(ctx, store, "kari", "ws-1", NewTrial("", 0), nil))
	assert.Equal(t, int64(FreeTrialGrantCredits), credits(t, store, "ws-1"))
}

// A workspace with a subscription keeps it, and the account keeps its trial.
func TestStartTrial_KeepsASubscription(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "paid", Plan: PlanTeam, Status: "active", SeatCount: 3, StripeSubscriptionID: "sub_1",
	}))
	_, err := store.GrantPaidCredits(ctx, PaidCredits{
		InvoiceID: "in_1", WorkspaceID: "paid", SubscriptionID: "sub_1",
		From: time.Now(), Until: time.Now().AddDate(0, 1, 0), Period: MonthlyAllowance(PlanTeam, 3),
	})
	require.NoError(t, err)

	assert.False(t, startsTrial(ctx, store, "kari", "paid", NewTrial("", 0), nil))

	sub, err := store.GetSubscription(ctx, "paid")
	require.NoError(t, err)
	assert.Equal(t, "active", sub.Status)
	assert.Equal(t, 3, sub.SeatCount)
	assert.Equal(t, MonthlyAllowance(PlanTeam, 3), credits(t, store, "paid"), "the credits of its plan and none of a trial")
	assert.True(t, startsTrial(ctx, store, "kari", "new", NewTrial("", 0), nil))
	assert.Equal(t, int64(FreeTrialGrantCredits), credits(t, store, "new"))
}

// With the release that gives the credits to the account, a workspace keeps what it
// has. One without an entry gets the credits that its next request gave it before.
// Its owner counts as an account that had them.
func TestMigration_CreditsOncePerAccount(t *testing.T) {
	store := newTrialTestStore(t)
	db, ctx := store.db, t.Context()
	seedWorkspace(t, store, "spent", "free")
	seedWorkspace(t, store, "before-the-credits", "free")
	_, err := store.GrantTrialCredits(ctx, "spent", 200_000)
	require.NoError(t, err)
	require.NoError(t, store.DeductCredits(ctx, "spent", 150_000, "ai_translation", "job:0"))
	_, err = db.ExecContext(ctx, `
		CREATE TABLE users (id TEXT PRIMARY KEY, onboarded_at TIMESTAMPTZ);
		CREATE TABLE workspace_members (workspace_id TEXT, user_id TEXT, role TEXT);
		INSERT INTO users VALUES ('kari', NULL), ('ola', NULL);
		INSERT INTO workspace_members VALUES ('before-the-credits', 'kari', 'owner'), ('spent', 'ola', 'member');
		DELETE FROM billing_schema_migrations WHERE version >= 13`)
	require.NoError(t, err)

	store, err = NewPgBillingStore(db)
	require.NoError(t, err)

	assert.Equal(t, int64(50_000), credits(t, store, "spent"))
	assert.Equal(t, int64(FreeTrialGrantCredits), credits(t, store, "before-the-credits"))
	from, to := ledgerWindow()
	entries, err := store.GetLedger(ctx, "before-the-credits", from, to)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "trial_grant", entries[0].Operation)
	assert.Equal(t, int64(FreeTrialGrantCredits), entries[0].BalanceAfter)

	assert.False(t, startsTrial(ctx, store, "kari", "second", NewTrial("", 0), nil))
	assert.Zero(t, credits(t, store, "second"))
	assert.True(t, startsTrial(ctx, store, "ola", "first", NewTrial("", 0), nil), "who only is a member has created none")
}

// An account that has a workspace, or had one from its sign-up, gets no trial with
// the release that brings the rule. One that only accepted an invitation keeps it.
func TestMigration_OneTrialForAnAccount(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	_, err := db.ExecContext(ctx, `
		CREATE TABLE users (id TEXT PRIMARY KEY, onboarded_at TIMESTAMPTZ);
		CREATE TABLE workspace_members (workspace_id TEXT, user_id TEXT, role TEXT);
		INSERT INTO users VALUES ('signed-up', NOW()), ('older-owner', NULL), ('invited', NULL);
		INSERT INTO workspace_members VALUES ('a', 'older-owner', 'owner'), ('b', 'older-owner', 'owner'), ('a', 'invited', 'member')`)
	require.NoError(t, err)
	store, err := NewPgBillingStore(db)
	require.NoError(t, err)

	for user, want := range map[string]bool{"signed-up": false, "older-owner": false, "invited": true} {
		assert.Equal(t, want, startsTrial(ctx, store, user, "new of "+user, NewTrial("", 0), nil), user)
	}
}
