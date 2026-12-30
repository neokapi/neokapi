package billing

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// creditStore is an empty store with the hooks of the worker, which send no email.
func creditStore(t *testing.T) (*PgBillingStore, *UsageHooks) {
	t.Helper()
	store, err := NewPgBillingStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	return store, &UsageHooks{Store: store}
}

func grant(t *testing.T, store *PgBillingStore, ws string, credits int64, source string) {
	t.Helper()
	require.NoError(t, store.GrantCredits(t.Context(), ws, credits, source))
}

// remindCredits runs one look of a server and returns its emails.
func remindCredits(store *PgBillingStore, mails *sentEmails) []string {
	server := &UsageHooks{Store: store, Notifier: &BillingNotifier{Store: store, Mailer: mails}}
	mails.sent = nil
	(&CreditReminder{Store: store, Hooks: server}).remind(context.Background(), time.Now())
	return mails.sent
}

func TestCreditReminder_CreditsThatTheWorkerSpent(t *testing.T) {
	store, worker := creditStore(t)
	mails := &sentEmails{}
	grant(t, store, "a", 1000, SourcePlan)

	worker.DeductTokens(t.Context(), "a", 790, "ai_translation", "job-1")
	assert.Empty(t, remindCredits(store, mails))
	worker.DeductTokens(t.Context(), "a", 10, "ai_translation", "job-2")
	assert.Equal(t, []string{"low a"}, remindCredits(store, mails))
	assert.Empty(t, remindCredits(store, mails), "a second look sends nothing again")

	worker.DeductTokens(t.Context(), "a", 500, "ai_translation", "job-3")
	assert.Equal(t, []string{"used up a"}, remindCredits(store, mails))
	assert.Empty(t, remindCredits(store, mails))

	// The server spends credits of the same workspace. The email is the same one.
	server := &UsageHooks{Store: store, Notifier: &BillingNotifier{Store: store, Mailer: mails}}
	server.DeductTokens(t.Context(), "a", 10, "ai_flow_run", "run-1")
	assert.Empty(t, mails.sent)

	// The next month is another occasion.
	_, err := store.db.ExecContext(t.Context(), `UPDATE billing_notices SET occasion = '2020-01'`)
	require.NoError(t, err)
	assert.Equal(t, []string{"used up a"}, remindCredits(store, mails))
}

func TestCreditReminder_WhichWorkspaces(t *testing.T) {
	store, worker := creditStore(t)
	ctx := t.Context()
	spend := func(ws string, tokens int) { worker.DeductTokens(ctx, ws, tokens, "ai_translation", ws) }
	given := func(ws string) {
		require.NoError(t, store.UpsertSubscription(ctx, &Subscription{WorkspaceID: ws, Plan: PlanTeam, Status: "active", SeatCount: 1}))
	}

	grant(t, store, "trial used up", 1000, SourceTrial)
	spend("trial used up", 1200)
	grant(t, store, "trial nearly used up", 1000, SourceTrial)
	spend("trial nearly used up", 999)
	grant(t, store, "month used up, pack left", 1000, SourcePlan)
	grant(t, store, "month used up, pack left", 5000, SourcePurchased)
	spend("month used up, pack left", 1500)
	grant(t, store, "unlimited", UnlimitedCredits, SourcePlan)
	spend("unlimited", 5_000_000)
	grant(t, store, "used up last month", 1000, SourceTrial)
	spend("used up last month", 1000)
	_, err := store.db.ExecContext(ctx, `UPDATE credit_ledger SET created_at = $1 WHERE workspace_id = 'used up last month'`,
		MonthStart(time.Now()).Add(-time.Hour))
	require.NoError(t, err)
	_, err = store.GrantTrialCredits(ctx, "never had credits", 0)
	require.NoError(t, err)

	// The worker is the first in a new month: the credits of the month are not there
	// yet, and the credits of the trial were used up before.
	given("Team, in a new month")
	grant(t, store, "Team, in a new month", 1000, SourceTrial)
	spend("Team, in a new month", 1500)

	// The credits of a subscription end with it, also after a withdrawal. Work that was
	// running then ends with a balance of zero.
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{WorkspaceID: "ended", Plan: PlanTeam, Status: "canceled", SeatCount: 1}))
	grant(t, store, "ended", 1000, SourceTrial)
	spend("ended", 1200)
	mails := &sentEmails{}
	(&UsageHooks{Store: store, Notifier: &BillingNotifier{Store: store, Mailer: mails}}).checkCreditThresholds(ctx, "ended")
	assert.Empty(t, mails.sent)

	assert.Equal(t, []string{"low month used up, pack left", "used up trial used up"},
		remindCredits(store, &sentEmails{}))
	left, err := store.CheckCredits(ctx, "Team, in a new month")
	require.NoError(t, err)
	assert.Equal(t, MonthlyAllowance(PlanTeam, 1)-500, left)
}

// The credits of a payment are for its period, and so are the emails about them: one of
// each kind for a period, also when it starts or ends in the middle of a month.
func TestCreditReminder_OnceForAPaidPeriod(t *testing.T) {
	store, worker := creditStore(t)
	ctx := t.Context()
	start := time.Now().UTC().Truncate(time.Second).AddDate(0, 0, -40)
	sub := &Subscription{WorkspaceID: "a", Plan: PlanTeam, Status: "active", SeatCount: 1, StripeSubscriptionID: "sub_1"}
	require.NoError(t, store.UpsertSubscription(ctx, sub))
	pay := func(invoice string, from time.Time) time.Time {
		until := from.AddDate(0, 0, 30)
		_, err := store.GrantPaidCredits(ctx, PaidCredits{
			InvoiceID: invoice, WorkspaceID: "a", SubscriptionID: "sub_1", From: from, Until: until, Period: 1000,
		})
		require.NoError(t, err)
		return until
	}
	mails := &sentEmails{}

	next := pay("in_1", start)
	worker.DeductTokens(ctx, "a", 850, "ai_translation", "job-1")
	assert.Equal(t, []string{"low a"}, remindCredits(store, mails))
	assert.True(t, next.Equal(mails.next["a"]), "the email has the day of the next payment: %s", mails.next["a"])
	assert.Empty(t, remindCredits(store, mails))
	worker.DeductTokens(ctx, "a", 200, "ai_translation", "job-2")
	assert.Equal(t, []string{"used up a"}, remindCredits(store, mails))
	assert.Empty(t, remindCredits(store, mails))
	_, err := store.db.ExecContext(ctx, `UPDATE credit_ledger SET created_at = $1`, next.Add(-time.Minute))
	require.NoError(t, err)

	// A payment starts a period. Nothing is spent in it yet.
	pay("in_2", next)
	assert.Empty(t, remindCredits(store, mails))
	worker.DeductTokens(ctx, "a", 900, "ai_translation", "job-3")
	assert.Equal(t, []string{"low a"}, remindCredits(store, mails))
	assert.Empty(t, remindCredits(store, mails))

	// While a payment is due, and after a cancellation, no next credits are known. The
	// owner gets the email about credits that are used up, and not the other one.
	_, err = store.db.ExecContext(ctx, `DELETE FROM billing_notices`)
	require.NoError(t, err)
	sub.Status = "past_due"
	require.NoError(t, store.UpsertSubscription(ctx, sub))
	assert.Empty(t, remindCredits(store, mails))
	worker.DeductTokens(ctx, "a", 100, "ai_translation", "job-4")
	assert.Equal(t, []string{"used up a"}, remindCredits(store, mails))
}

func TestCreditReminder_TriesAFailedEmailAgain(t *testing.T) {
	store, worker := creditStore(t)
	grant(t, store, "a", 1000, SourceTrial)
	worker.DeductTokens(t.Context(), "a", 1000, "ai_translation", "job-1")
	mails := &sentEmails{err: errors.New("the mail server is away")}
	assert.Empty(t, remindCredits(store, mails))
	mails.err = nil
	assert.Equal(t, []string{"used up a"}, remindCredits(store, mails))
}

// Several servers look at the same time, while one of them also spends credits. Each
// workspace gets one email.
func TestCreditReminder_OneOfSeveralServers(t *testing.T) {
	store, worker := creditStore(t)
	var want []string
	for i := range 20 {
		ws := "ws-" + strconv.Itoa(i)
		grant(t, store, ws, 1000, SourceTrial)
		worker.DeductTokens(t.Context(), ws, 1000, "ai_translation", ws)
		want = append(want, "used up "+ws)
	}
	mails := &sentEmails{}
	server := &UsageHooks{Store: store, Notifier: &BillingNotifier{Store: store, Mailer: mails}}
	var servers sync.WaitGroup
	for range 4 {
		servers.Go(func() {
			(&CreditReminder{Store: store, Hooks: server}).remind(context.Background(), time.Now())
		})
	}
	servers.Go(func() { server.DeductTokens(context.Background(), "ws-7", 10, "ai_flow_run", "run-1") })
	servers.Wait()
	slices.Sort(want)
	slices.Sort(mails.sent)
	assert.Equal(t, want, mails.sent)
}
