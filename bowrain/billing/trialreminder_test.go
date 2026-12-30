package billing

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/platformconfig"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// remindedStore is a store with trials that end at the given times from now, while
// payment is open.
func remindedStore(t *testing.T, now time.Time, ends map[string]time.Duration) *PgBillingStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	_, err := db.ExecContext(t.Context(),
		`CREATE TABLE IF NOT EXISTS workspaces (id TEXT PRIMARY KEY, plan TEXT NOT NULL DEFAULT 'free')`)
	require.NoError(t, err)
	store, err := NewPgBillingStore(db)
	require.NoError(t, err)
	_, err = platformconfig.NewStore(db)
	require.NoError(t, err)
	setPaymentOpen(t, store, true)
	for ws, in := range ends {
		_, err := db.ExecContext(t.Context(),
			`INSERT INTO subscriptions (id, workspace_id, stripe_customer_id, stripe_subscription_id, plan, status, trial_ends_at)
			 VALUES ($1, $1, '', '', 'team', 'trialing', $2)`, ws, now.Add(in).UTC())
		require.NoError(t, err)
	}
	return store
}

func setPaymentOpen(t *testing.T, store *PgBillingStore, open bool) {
	t.Helper()
	value := []byte("false")
	if open {
		value = []byte("true")
	}
	require.NoError(t, platformconfig.Write(t.Context(), store.db, platformconfig.KeyPaymentOpen, value, "test"))
}

// sentTo runs one look of a reminder and returns the workspaces that got an email.
func sentTo(t *testing.T, store TrialReminderStore, now time.Time, fail func(ws string) error) []string {
	t.Helper()
	var sent []string
	r := &TrialReminder{Store: store, Send: func(_ context.Context, trial EndingTrial) error {
		if fail != nil {
			if err := fail(trial.WorkspaceID); err != nil {
				return err
			}
		}
		sent = append(sent, trial.WorkspaceID)
		return nil
	}}
	r.remind(t.Context(), now)
	return sent
}

const day = 24 * time.Hour

func TestTrialReminder_OnceForEachEnd(t *testing.T) {
	now := time.Now()
	store := remindedStore(t, now, map[string]time.Duration{
		"over": -time.Hour, "tomorrow": day, "soon": 2*day + 500*time.Millisecond, "later": 4 * day,
	})

	assert.Equal(t, []string{"tomorrow", "soon"}, sentTo(t, store, now, nil))
	assert.Empty(t, sentTo(t, store, now, nil), "a second look sends nothing again")
	assert.Equal(t, []string{"later"}, sentTo(t, store, now.Add(day+time.Hour), nil))

	// A trial that gets more days has a new end, and a new email before it.
	_, err := store.db.ExecContext(t.Context(),
		`UPDATE subscriptions SET trial_ends_at = $1 WHERE workspace_id = 'tomorrow'`, now.Add(10*day).UTC())
	require.NoError(t, err)
	assert.Empty(t, sentTo(t, store, now, nil))
	assert.Equal(t, []string{"tomorrow"}, sentTo(t, store, now.Add(8*day), nil))
}

func TestTrialReminder_NotForAWorkspaceWithoutAnEnd(t *testing.T) {
	now := time.Now()
	store := remindedStore(t, now, map[string]time.Duration{"trial": day, "paid": day, "with a card": day})
	_, err := store.db.ExecContext(t.Context(),
		`UPDATE subscriptions SET status = 'active', stripe_subscription_id = 'sub_1' WHERE workspace_id = 'paid'`)
	require.NoError(t, err)
	// Link sends the email before the first payment of a trial with a card.
	_, err = store.db.ExecContext(t.Context(),
		`UPDATE subscriptions SET stripe_subscription_id = 'sub_2' WHERE workspace_id = 'with a card'`)
	require.NoError(t, err)

	setPaymentOpen(t, store, false)
	assert.Empty(t, sentTo(t, store, now, nil), "while payment is closed, no trial ends")
	setPaymentOpen(t, store, true)
	assert.Equal(t, []string{"trial"}, sentTo(t, store, now, nil))
}

// The trial of a workspace in the Stripe sandbox ends also while payment is closed.
func TestTrials_EndInTheSandbox(t *testing.T) {
	now := time.Now()
	store := remindedStore(t, now, map[string]time.Duration{"soon": day, "over": -time.Hour, "real": -time.Hour})
	_, err := store.db.ExecContext(t.Context(), `UPDATE subscriptions SET stripe_sandbox = true WHERE workspace_id <> 'real'`)
	require.NoError(t, err)
	setPaymentOpen(t, store, false)

	assert.Equal(t, []string{"soon"}, sentTo(t, store, now, nil))
	ended, err := store.ExpireTrials(t.Context(), now, 10)
	require.NoError(t, err)
	require.Len(t, ended, 1)
	assert.Equal(t, "over", ended[0].WorkspaceID)
}

func TestTrialReminder_TriesAFailedEmailAgain(t *testing.T) {
	now := time.Now()
	store := remindedStore(t, now, map[string]time.Duration{"a": day, "b": 2 * day})
	down := func(ws string) error {
		if ws == "a" {
			return errors.New("the mail server is away")
		}
		return nil
	}
	assert.Equal(t, []string{"b"}, sentTo(t, store, now, down))
	assert.Equal(t, []string{"a"}, sentTo(t, store, now.Add(emailInterval), nil))
}

func TestTrialReminder_SendsMoreThanOneBatch(t *testing.T) {
	now := time.Now()
	ends := map[string]time.Duration{}
	for i := range trialReminderBatch + 5 {
		ends[time.Duration(i).String()] = day + time.Duration(i)*time.Second
	}
	assert.Len(t, sentTo(t, remindedStore(t, now, ends), now, nil), trialReminderBatch+5)
}

// Several servers look at the same time. Each trial gets one email.
func TestTrialReminder_OneOfSeveralServers(t *testing.T) {
	now := time.Now()
	ends := map[string]time.Duration{}
	for i := range 40 {
		ends[time.Duration(i).String()] = day + time.Duration(i)*time.Second
	}
	store := remindedStore(t, now, ends)

	var mu sync.Mutex
	sent := map[string]int{}
	var servers sync.WaitGroup
	for range 4 {
		servers.Go(func() {
			(&TrialReminder{Store: store, Send: func(_ context.Context, trial EndingTrial) error {
				mu.Lock()
				defer mu.Unlock()
				sent[trial.WorkspaceID]++
				return nil
			}}).remind(context.Background(), now)
		})
	}
	servers.Wait()
	assert.Len(t, sent, len(ends))
	for ws, n := range sent {
		assert.Equal(t, 1, n, ws)
	}
}
