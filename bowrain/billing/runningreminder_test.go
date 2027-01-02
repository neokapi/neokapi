package billing

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// firstPaid is the first payment of the subscription sub_1, on the last day of a month.
var firstPaid = time.Date(2027, 1, 31, 10, 0, 0, 0, time.UTC)

// runningStore is a store with the workspace "a", which pays for Team with sub_1.
func runningStore(t *testing.T) *PgBillingStore {
	t.Helper()
	store, err := NewPgBillingStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	subscribed(t, store, "a", "sub_1", PlanTeam)
	bought(t, store, Purchase{WorkspaceID: "a", ID: "in_1", Kind: PurchasePlan, SubscriptionID: "sub_1", Plan: PlanTeam, BoughtAt: firstPaid})
	return store
}

func subscribed(t *testing.T, store *PgBillingStore, ws, sub string, plan Plan) {
	t.Helper()
	_, err := store.db.ExecContext(t.Context(),
		`INSERT INTO subscriptions (id, workspace_id, stripe_customer_id, stripe_subscription_id, plan, status)
		 VALUES ($1, $1, 'cus_' || $1, $2, $3, 'active')`, ws, sub, string(plan))
	require.NoError(t, err)
}

func bought(t *testing.T, store *PgBillingStore, p Purchase) {
	t.Helper()
	require.NoError(t, store.RecordPurchase(t.Context(), p))
}

func change(t *testing.T, store *PgBillingStore, set string, args ...any) {
	t.Helper()
	_, err := store.db.ExecContext(t.Context(), `UPDATE subscriptions SET `+set, args...)
	require.NoError(t, err)
}

// runningEmails looks for the emails that are due at a time, and returns the sent ones.
func runningEmails(t *testing.T, store *PgBillingStore, now time.Time, failure error) []string {
	t.Helper()
	mails := &sentEmails{err: failure}
	(&BillingNotifier{Store: store, Mailer: mails}).NotifyRunning(t.Context(), now)
	return mails.sent
}

func on(month time.Month, day int) time.Time {
	return time.Date(2027, month, day, 12, 0, 0, 0, time.UTC)
}

func TestRunningReminder_EveryFiveMonths(t *testing.T) {
	store := runningStore(t)

	assert.Empty(t, runningEmails(t, store, on(6, 29), nil))
	assert.Equal(t, []string{"running a 2027-06-30"}, runningEmails(t, store, on(6, 30), nil))
	assert.Empty(t, runningEmails(t, store, on(6, 30), nil), "a second look sends nothing again")
	assert.Empty(t, runningEmails(t, store, on(11, 29), nil))
	assert.Equal(t, []string{"running a 2027-11-30"}, runningEmails(t, store, on(12, 4), nil))

	// After a long outage, one email follows and not one for each that was due.
	assert.Equal(t, []string{"running a 2029-02-28"}, runningEmails(t, store, on(1, 1).AddDate(2, 2, 0), nil))
	assert.Empty(t, runningEmails(t, store, on(1, 1).AddDate(2, 2, 1), nil))
}

func TestRunningReminder_TriesAFailedEmailAgain(t *testing.T) {
	store := runningStore(t)
	assert.Empty(t, runningEmails(t, store, on(7, 1), errors.New("the mail server is away")))
	assert.Equal(t, []string{"running a 2027-06-30"}, runningEmails(t, store, on(7, 3), nil))
}

// The months are those of the subscription, and not of the last plan.
func TestRunningReminder_AChangeOfThePlanStartsNothingAgain(t *testing.T) {
	store := runningStore(t)
	bought(t, store, Purchase{WorkspaceID: "a", ID: "in_2", Kind: PurchasePlan, SubscriptionID: "sub_1", Plan: PlanTeam, BoughtAt: on(5, 1)})
	assert.Equal(t, []string{"running a 2027-06-30"}, runningEmails(t, store, on(7, 1), nil))

	// Another subscription is another contract.
	change(t, store, `stripe_subscription_id = 'sub_2'`)
	assert.Empty(t, runningEmails(t, store, on(12, 1), nil), "nothing is paid yet")
	bought(t, store, Purchase{WorkspaceID: "a", ID: "in_3", Kind: PurchasePlan, SubscriptionID: "sub_2", Plan: PlanPro, BoughtAt: on(8, 15)})
	assert.Empty(t, runningEmails(t, store, on(12, 1), nil))
	assert.Equal(t, []string{"running a 2028-01-15"}, runningEmails(t, store, on(1, 16).AddDate(1, 0, 0), nil))
}

func TestRunningReminder_OnlyForAPlanThatRuns(t *testing.T) {
	store := runningStore(t)
	due := on(7, 1)

	for name, set := range map[string][2]string{
		"canceled at the end of the month": {`cancel_at = '2027-07-31'`, `cancel_at = NULL`},
		"ended":                            {`status = 'canceled'`, `status = 'active'`},
		"a payment that failed":            {`status = 'past_due'`, `status = 'active'`},
		"sold by hand":                     {`plan = 'enterprise'`, `plan = 'team'`},
		"without a subscription in Stripe": {`stripe_subscription_id = ''`, `stripe_subscription_id = 'sub_1'`},
	} {
		change(t, store, set[0])
		assert.Empty(t, runningEmails(t, store, due, nil), name)
		change(t, store, set[1])
	}

	// A trial and a credit pack are no payment for a plan.
	subscribed(t, store, "trial", "sub_trial", PlanPro)
	bought(t, store, Purchase{WorkspaceID: "trial", ID: "sub_trial", Kind: PurchaseTrial, SubscriptionID: "sub_trial", Plan: PlanPro, BoughtAt: firstPaid})
	bought(t, store, Purchase{WorkspaceID: "trial", ID: "cs_1", Kind: PurchaseCredits, BoughtAt: firstPaid})

	// The failed payment went through, so the email follows.
	assert.Equal(t, []string{"running a 2027-06-30"}, runningEmails(t, store, due, nil))
}
