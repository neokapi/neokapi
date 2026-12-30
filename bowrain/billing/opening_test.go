package billing

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// team is the trial of the default settings while payment is closed.
func team() Trial { return NewTrial("", 0) }

func days(n int) time.Time { return time.Now().UTC().AddDate(0, 0, n) }

// record writes the billing record and the plan of a workspace.
func record(t *testing.T, store *PgBillingStore, id string, sub Subscription) {
	t.Helper()
	sub.WorkspaceID, sub.SeatCount = id, max(sub.SeatCount, 1)
	require.NoError(t, store.UpsertSubscription(t.Context(), &sub))
	seedWorkspace(t, store, id, string(sub.Plan))
}

// assertTrial checks that a workspace is in a trial on Team, and when that ends.
func assertTrial(t *testing.T, store *PgBillingStore, id string, ends time.Time) {
	t.Helper()
	sub, err := store.GetSubscription(t.Context(), id)
	require.NoError(t, err, id)
	assert.Equal(t, PlanTeam, sub.Plan, id)
	assert.Equal(t, "trialing", sub.Status, id)
	assert.Equal(t, "team", workspacePlan(t, store, id), id)
	require.NotNil(t, sub.TrialEndsAt, id)
	assert.WithinDuration(t, ends, *sub.TrialEndsAt, time.Minute, id)
}

// While payment is closed, the date of a trial has no effect.
func TestExpireTrials_NoneWhilePaymentIsClosed(t *testing.T) {
	store := newClosedStore(t)
	startTrial(t, store, "ws-1")
	seedWorkspace(t, store, "ws-1", "team")

	expired, err := store.ExpireTrials(t.Context(), days(400), 100)
	require.NoError(t, err)
	assert.Empty(t, expired)
	assertTrial(t, store, "ws-1", days(14))

	setting(t, store, "billing.payment_open", false)
	expired, err = store.ExpireTrials(t.Context(), days(400), 100)
	require.NoError(t, err)
	assert.Empty(t, expired)
}

// Every trial has at least its 14 days from the moment payment opens: one that is
// long over, one with days left, one with more days, and a workspace that was on
// Free. A plan that somebody pays for or was given stays as it is.
func TestOpenPayment_GivesEveryTrialItsDays(t *testing.T) {
	store := newClosedStore(t)
	ctx := t.Context()
	over, soon, later := days(-90), days(3), days(40)
	record(t, store, "over", Subscription{Plan: PlanTeam, Status: "trialing", TrialEndsAt: &over})
	record(t, store, "soon", Subscription{Plan: PlanTeam, Status: "trialing", TrialEndsAt: &soon})
	record(t, store, "later", Subscription{Plan: PlanTeam, Status: "trialing", TrialEndsAt: &later})
	record(t, store, "undated", Subscription{Plan: PlanTeam, Status: "trialing"})
	record(t, store, "free", Subscription{Plan: PlanNone, Status: "active"})
	seedWorkspace(t, store, "bare", "free")
	record(t, store, "given", Subscription{Plan: PlanEnterprise, Status: "active"})
	record(t, store, "paid", Subscription{Plan: PlanTeam, Status: "active", SeatCount: 4, StripeSubscriptionID: "sub_1"})
	before, err := store.TrialsToOpen(ctx)
	require.NoError(t, err)

	opened, trials, err := store.OpenPayment(ctx, "asta@fernwell.test", team(), time.Now())

	require.NoError(t, err)
	assert.True(t, opened)
	assert.Equal(t, int64(6), trials)
	assert.Equal(t, trials, before, "the confirmation shows the same number")
	for _, id := range []string{"over", "soon", "undated", "free", "bare"} {
		assertTrial(t, store, id, days(14))
	}
	assertTrial(t, store, "later", later)
	for id, plan := range map[string]Plan{"given": PlanEnterprise, "paid": PlanTeam} {
		sub, err := store.GetSubscription(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, plan, sub.Plan, id)
		assert.Equal(t, "active", sub.Status, id)
		assert.Nil(t, sub.TrialEndsAt, id)
	}

	var by string
	require.NoError(t, store.db.QueryRowContext(ctx,
		`SELECT updated_by FROM platform_config WHERE key = 'billing.payment_open' AND value = 'true'`).Scan(&by))
	assert.Equal(t, "asta@fernwell.test", by)
	expired, err := store.ExpireTrials(ctx, time.Now(), 100)
	require.NoError(t, err)
	assert.Empty(t, expired, "nobody is locked out on the first day")
	expired, err = store.ExpireTrials(ctx, days(15), 100)
	require.NoError(t, err)
	assert.Len(t, expired, 5)
}

// Two people who open payment at the same time open it once.
func TestOpenPayment_Once(t *testing.T) {
	store := newClosedStore(t)
	startTrial(t, store, "ws-1")
	var wg sync.WaitGroup
	var opened [4]bool
	for i := range opened {
		wg.Go(func() {
			var err error
			opened[i], _, err = store.OpenPayment(t.Context(), "asta", team(), days(i))
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	n := 0
	for _, o := range opened {
		if o {
			n++
		}
	}
	assert.Equal(t, 1, n)

	again, trials, err := store.OpenPayment(t.Context(), "asta", team(), days(30))
	require.NoError(t, err)
	assert.False(t, again)
	assert.Zero(t, trials)
	sub, err := store.GetSubscription(t.Context(), "ws-1")
	require.NoError(t, err)
	assert.True(t, sub.TrialEndsAt.Before(days(20)), "a second opening moves no date")
}

// A closed payment ends the read-only state, and a second opening gives nobody a
// shorter time than the first one did.
func TestClosePayment(t *testing.T) {
	store := newClosedStore(t)
	ctx := t.Context()
	over, long := days(-1), days(60)
	_, _, err := store.OpenPayment(ctx, "asta", team(), days(-20))
	require.NoError(t, err)
	record(t, store, "over", Subscription{Plan: PlanTeam, Status: "trialing", TrialEndsAt: &over})
	record(t, store, "long", Subscription{Plan: PlanTeam, Status: "trialing", TrialEndsAt: &long})
	record(t, store, "ended", Subscription{Plan: PlanNone, Status: "canceled"})
	record(t, store, "unpaid", Subscription{Plan: PlanNone, Status: "unpaid", StripeSubscriptionID: "sub_1"})
	record(t, store, "paid", Subscription{Plan: PlanTeam, Status: "active", StripeSubscriptionID: "sub_2"})
	seedWorkspace(t, store, "further", "free")
	_, err = store.ExpireTrials(ctx, time.Now(), 100)
	require.NoError(t, err)
	assert.Equal(t, "free", workspacePlan(t, store, "over"))

	closed, trials, err := store.ClosePayment(ctx, "asta", team(), time.Now())

	require.NoError(t, err)
	assert.True(t, closed)
	assert.Equal(t, int64(3), trials)
	for _, id := range []string{"over", "ended", "further"} {
		assertTrial(t, store, id, days(14))
	}
	assertTrial(t, store, "long", long)
	assert.Equal(t, "free", workspacePlan(t, store, "unpaid"), "its subscription in Stripe is open")
	assert.Equal(t, "team", workspacePlan(t, store, "paid"))
	expired, err := store.ExpireTrials(ctx, days(400), 100)
	require.NoError(t, err)
	assert.Empty(t, expired)

	_, _, err = store.OpenPayment(ctx, "asta", team(), days(20))
	require.NoError(t, err)
	assertTrial(t, store, "over", days(34))
	assertTrial(t, store, "long", long)
}

// The workspaces that were on Free count as in their trial. Their balance stays,
// and so does every plan that was given.
func TestOpenTrials(t *testing.T) {
	store := newClosedStore(t)
	ctx := t.Context()
	date := days(9)
	record(t, store, "spent", Subscription{Plan: PlanNone, Status: "active"})
	_, err := store.GrantTrialCredits(ctx, "spent", 200_000)
	require.NoError(t, err)
	require.NoError(t, store.DeductCredits(ctx, "spent", 210_000, "ai_translation", "job:0"))
	record(t, store, "unsynced", Subscription{Plan: PlanTeam, Status: "trialing", TrialEndsAt: &date})
	seedWorkspace(t, store, "unsynced", "free")
	record(t, store, "given in a trial", Subscription{Plan: PlanEnterprise, Status: "trialing", TrialEndsAt: &date})
	record(t, store, "given", Subscription{Plan: PlanEnterprise, Status: "active"})

	n, err := store.OpenTrials(ctx, team(), "spent")
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	assertTrial(t, store, "spent", days(14))
	assert.Equal(t, int64(-10_000), credits(t, store, "spent"))
	assert.Equal(t, "free", workspacePlan(t, store, "unsynced"), "only the workspace that was named")

	_, err = store.OpenTrials(ctx, team(), "")
	require.NoError(t, err)
	assertTrial(t, store, "unsynced", date)
	for _, id := range []string{"given in a trial", "given"} {
		sub, err := store.GetSubscription(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, PlanEnterprise, sub.Plan, id)
		assert.Equal(t, "active", sub.Status, id)
		assert.Nil(t, sub.TrialEndsAt, id)
	}

	n, err = store.OpenTrials(ctx, team(), "")
	require.NoError(t, err)
	assert.Zero(t, n, "a second start changes nothing")
}

// While payment is closed, a further workspace of an account has a trial too. The
// credits are for the account, so it has none.
func TestStartTrial_EveryWorkspaceWhilePaymentIsClosed(t *testing.T) {
	store := newClosedStore(t)
	ctx := t.Context()
	for i, tc := range []struct {
		user, ws string
		credited bool
	}{{"kari", "first", true}, {"kari", "second", false}, {"", "without an owner", false}} {
		started, credited := StartTrial(ctx, store, tc.user, tc.ws, team(), nil)
		assert.True(t, started, i)
		assert.Equal(t, tc.credited, credited, i)
	}
	assert.Equal(t, int64(FreeTrialGrantCredits), credits(t, store, "first"))
	assert.Zero(t, credits(t, store, "second"))
	assert.Zero(t, credits(t, store, "without an owner"))
}

func TestWriteGate(t *testing.T) {
	store := newClosedStore(t)
	ctx := t.Context()
	open := true
	gate := &WriteGate{PaymentOpen: func() bool { return open }, Store: store}
	date := days(-1)
	record(t, store, "trial", Subscription{Plan: PlanTeam, Status: "trialing", TrialEndsAt: &date})
	record(t, store, "trying again", Subscription{Plan: PlanTeam, Status: "past_due", StripeSubscriptionID: "sub_1"})
	record(t, store, "given", Subscription{Plan: PlanEnterprise, Status: "active"})
	record(t, store, "trial over", Subscription{Plan: PlanNone, Status: "active", TrialEndsAt: &date})
	record(t, store, "ended", Subscription{Plan: PlanNone, Status: "canceled"})
	record(t, store, "unpaid", Subscription{Plan: PlanNone, Status: "unpaid", StripeSubscriptionID: "sub_2"})
	record(t, store, "to start", Subscription{Plan: PlanNone, Status: StatusTrialOffered, StripeCustomerID: "cus_2"})
	record(t, store, "customer only", Subscription{Plan: PlanNone, Status: "active", StripeCustomerID: "cus_1"})
	seedWorkspace(t, store, "further", "free")

	for id, want := range map[string]ReadOnlyReason{
		"trial": "", "trying again": "", "given": "", "gone": "", "": "",
		"to start":   ReadOnlyTrialOffered,
		"trial over": ReadOnlyTrialEnded, "ended": ReadOnlySubscriptionEnded, "unpaid": ReadOnlyPaymentFailed,
		"customer only": ReadOnlyNoSubscription, "further": ReadOnlyNoSubscription,
	} {
		open = true
		got, err := gate.Check(ctx, id)
		require.NoError(t, err, id)
		if want == "" {
			assert.Nil(t, got, id)
			continue
		}
		require.NotNil(t, got, id)
		assert.Equal(t, want, got.Reason, id)
		assert.Contains(t, got.Error(), "You can still read and export everything.")
		open = false
		got, err = gate.Check(ctx, id)
		require.NoError(t, err, id)
		assert.Nil(t, got, "payment is closed: %s", id)
	}
	assert.Nil(t, (*WriteGate)(nil).CheckPlan(ctx, "further", PlanNone), "a server without billing")

	// The mark counts only for a subscription at Stripe.
	for _, id := range []string{"trial", "trying again", "given"} {
		changed, err := store.SetEditorsOverSeats(ctx, id, true)
		require.NoError(t, err)
		assert.True(t, changed, id)
		changed, err = store.SetEditorsOverSeats(ctx, id, true)
		require.NoError(t, err)
		assert.False(t, changed, id)
	}
	changed, err := store.SetEditorsOverSeats(ctx, "further", true)
	require.NoError(t, err)
	assert.False(t, changed, "without a billing record")
	open = true
	for id, want := range map[string]ReadOnlyReason{"trial": "", "given": "", "trying again": ReadOnlyTooManyEditors} {
		got, err := gate.Check(ctx, id)
		require.NoError(t, err)
		if want == "" {
			assert.Nil(t, got, id)
		} else if assert.NotNil(t, got, id) {
			assert.Equal(t, want, got.Reason, id)
			assert.Contains(t, got.Error(), "more editors than paid seats")
		}
	}
	editors, countErr := 2, error(nil)
	gate.CountEditors = func(_ context.Context, sub *Subscription) (int, error) {
		assert.Equal(t, "trying again", sub.WorkspaceID)
		return editors, countErr
	}
	assert.Equal(t, &ReadOnlyError{Reason: ReadOnlyTooManyEditors, Editors: 2, Seats: 1}, gate.CheckPlan(ctx, "trying again", PlanTeam))
	countErr = errors.New("no connection")
	assert.Equal(t, &ReadOnlyError{Reason: ReadOnlyTooManyEditors}, gate.CheckPlan(ctx, "trying again", PlanTeam))
	editors, countErr = 1, nil
	assert.Nil(t, gate.CheckPlan(ctx, "trying again", PlanTeam), "the editors fit")
	editors, open = 2, false
	assert.Nil(t, gate.CheckPlan(ctx, "trying again", PlanTeam), "payment is closed")

	open = true
	_, err = store.db.ExecContext(ctx, `ALTER TABLE workspaces RENAME TO hidden`)
	require.NoError(t, err)
	_, err = gate.Check(ctx, "further")
	require.Error(t, err, "a failed read is no answer")
	var readOnly *ReadOnlyError
	assert.NotErrorAs(t, err, &readOnly)
}
