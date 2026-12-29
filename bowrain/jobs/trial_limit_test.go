package jobs

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// Only this month's calls that credits pay for count for the limit of a trial.
func TestCreditTokens(t *testing.T) {
	db := pgtest.NewTestDB(t)
	quota, err := NewQuotaStore(db)
	require.NoError(t, err)
	storekeytest.Workspace(t, db, "ws-1", "acme")
	storekeytest.Workspace(t, db, "ws-2", "other")
	record := func(workspaceID string, tokens int, noCredits bool) {
		t.Helper()
		require.NoError(t, quota.RecordUsage(t.Context(), AIUsageRecord{
			WorkspaceID: workspaceID, ProjectID: "p", Model: "m", TotalTokens: tokens, NoCredits: noCredits,
		}))
	}
	record("ws-1", 700, false)
	_, err = db.ExecContext(t.Context(), `UPDATE ai_usage SET created_at = created_at - INTERVAL '1 month'`)
	require.NoError(t, err)
	record("ws-1", 100, false)
	record("ws-1", 20, false)
	record("ws-1", 5_000, true)
	record("ws-2", 3, false)

	tokens, ownLimit, err := quota.CreditTokens(t.Context(), "ws-1")
	require.NoError(t, err)
	assert.Equal(t, int64(120), tokens)
	assert.False(t, ownLimit)

	remaining, err := quota.CheckQuota(t.Context(), "ws-1")
	require.NoError(t, err)
	assert.Equal(t, DefaultMonthlyQuota-5_120, remaining, "the monthly ceiling counts every call")

	_, err = db.ExecContext(t.Context(), `INSERT INTO ai_quotas (workspace_slug, monthly_limit) SELECT workspace_slug, 30000000 FROM ai_usage WHERE workspace_id = 'ws-1' LIMIT 1`)
	require.NoError(t, err)
	_, ownLimit, err = quota.CreditTokens(t.Context(), "ws-1")
	require.NoError(t, err)
	assert.True(t, ownLimit)
	_, ownLimit, err = quota.CreditTokens(t.Context(), "ws-2")
	require.NoError(t, err)
	assert.False(t, ownLimit)
}

// uncharged is a billing store that charges nothing.
type uncharged struct{ *billing.PgBillingStore }

func (uncharged) DeductCredits(context.Context, string, int64, string, string) error {
	return errors.New("the credits could not be charged")
}

// A trial whose credits are never charged stops at its monthly limit. A job on the
// workspace's own key goes on.
func TestTrialLimit_StopsWorkThatIsNotCharged(t *testing.T) {
	f := newBillingWorkerFixture(t)
	f.billing.LimitTrials(f.quota)
	f.deps.BillingHooks = &billing.UsageHooks{Store: uncharged{f.billing}}
	storekeytest.Workspace(t, f.db, "ws-trial", "acme-ws-trial")
	require.NoError(t, f.billing.UpsertSubscription(t.Context(), &billing.Subscription{
		WorkspaceID: "ws-trial", Plan: billing.PlanTeam, Status: "trialing", SeatCount: 1,
	}))
	_, err := f.billing.GrantTrialCredits(t.Context(), "ws-trial", billing.FreeTrialGrantCredits)
	require.NoError(t, err)

	run := func(locale, providerConfigID string) (*TranslationJob, error) {
		job := creditJob(f, "job-"+locale, "ws-trial", providerConfigID)
		job.TargetLocale = locale
		return runThroughWorker(t, f, job)
	}
	used := func() int64 {
		tokens, _, err := f.quota.CreditTokens(t.Context(), "ws-trial")
		require.NoError(t, err)
		return tokens
	}

	job, err := run("fr", "cfg-1")
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, job.Status)
	assert.Zero(t, used(), "work on the own key does not count")

	job, err = run("de", "platform")
	require.NoError(t, err)
	assert.Positive(t, used())
	assert.Equal(t, int64(job.TokensUsed), used())
	balance, err := f.billing.CheckCredits(t.Context(), "ws-trial")
	require.NoError(t, err)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), balance, "nothing was charged")

	require.NoError(t, f.quota.RecordUsage(t.Context(), AIUsageRecord{
		WorkspaceID: "ws-trial", ProjectID: f.projectID, Model: "demo", TotalTokens: billing.TrialMonthlyTokens,
	}))
	job, err = run("es", "platform")
	require.ErrorIs(t, err, resilience.ErrNeedsCredits)
	assert.Zero(t, job.DoneBlocks)
	job, err = run("nb", "cfg-1")
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, job.Status)
}
