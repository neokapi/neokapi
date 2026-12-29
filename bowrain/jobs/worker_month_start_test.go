package jobs

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/resilience"
)

// newMonth gives a workspace a plan without a payment and the credits of last month, all
// of them used. No request has reached the server in this month.
func newMonth(t *testing.T, f *billingWorkerFixture, sub *billing.Subscription) {
	t.Helper()
	ctx, wsID := t.Context(), sub.WorkspaceID
	require.NoError(t, f.billing.UpsertSubscription(ctx, sub))
	_, err := f.billing.GrantTrialCredits(ctx, wsID, 0)
	require.NoError(t, err)
	require.NoError(t, f.billing.GrantCredits(ctx, wsID, 100, billing.SourcePlan))
	require.NoError(t, f.billing.DeductCredits(ctx, wsID, 100, "ai_translation", "last month"))
	_, err = f.db.ExecContext(ctx,
		`UPDATE credit_allocations
		 SET week_start = week_start - INTERVAL '1 month', week_end = week_end - INTERVAL '1 month'
		 WHERE workspace_id = $1 AND source = 'plan'`, wsID)
	require.NoError(t, err)
}

// The worker is the first to need the credits of a new month, as in a workspace that
// only drafts on a schedule.
func TestWorkerCredits_FirstJobOfAMonth(t *testing.T) {
	t.Run("team with two seats", func(t *testing.T) {
		f := newBillingWorkerFixture(t)
		newMonth(t, f, &billing.Subscription{WorkspaceID: "ws", Plan: billing.PlanTeam, Status: "active", SeatCount: 2})
		job, err := runThroughWorker(t, f, creditJob(f, "job", "ws", "platform"))
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, job.Status)
		assert.Equal(t, 2, frenchDrafted(t, f))
		alloc, err := f.billing.GetCurrentAllocation(t.Context(), "ws")
		require.NoError(t, err)
		assert.Equal(t, int64(2*billing.TeamCreditsPerEditor), alloc.CreditsTotal)
		assert.Equal(t, billing.TokensToCredits(job.TokensUsed), alloc.CreditsUsed)
	})
	for name, sub := range map[string]billing.Subscription{
		"no payment yet":     {Plan: billing.PlanTeam, Status: "active", SeatCount: 1, StripeSubscriptionID: "sub_1"},
		"trial":              {Plan: billing.PlanTeam, Status: "trialing", SeatCount: 1},
		"ended subscription": {Plan: billing.PlanNone, Status: "canceled", SeatCount: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBillingWorkerFixture(t)
			sub.WorkspaceID = "ws"
			newMonth(t, f, &sub)
			_, err := runThroughWorker(t, f, creditJob(f, "job", "ws", "platform"))
			require.ErrorIs(t, err, resilience.ErrNeedsCredits)
			assert.Zero(t, frenchDrafted(t, f))
		})
	}
}

func TestWorkerCredits_TwoWorkersStartAMonth(t *testing.T) {
	f := newBillingWorkerFixture(t)
	newMonth(t, f, &billing.Subscription{WorkspaceID: "ws", Plan: billing.PlanTeam, Status: "active", SeatCount: 2})
	languages := []string{"fr", "de"}
	for _, language := range languages {
		job := creditJob(f, "job-"+language, "ws", "platform")
		job.TargetLocale = language
		require.NoError(t, f.deps.JobStore.CreateJob(t.Context(), job))
	}
	errs := make([]error, len(languages))
	var wg sync.WaitGroup
	for i, language := range languages {
		wg.Go(func() { errs[i] = processJobWithDeps(t.Context(), f.deps, "job-"+language) })
	}
	wg.Wait()

	var used int64
	for i, language := range languages {
		require.NoError(t, errs[i])
		job, err := f.deps.JobStore.GetJob(t.Context(), "job-"+language)
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, job.Status)
		used += billing.TokensToCredits(job.TokensUsed)
	}
	balance, err := f.billing.CheckCredits(t.Context(), "ws")
	require.NoError(t, err)
	assert.Equal(t, 2*billing.TeamCreditsPerEditor-used, balance)
}
