package jobs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// The default ceiling leaves out the calls that credits pay for, where credits limit
// them. Every other ceiling counts every call.
func TestMonthlyCeiling_CallsThatCreditsPayFor(t *testing.T) {
	db := pgtest.NewTestDB(t)
	quota, err := NewQuotaStore(db)
	require.NoError(t, err)
	bills, err := billing.NewPgBillingStore(db)
	require.NoError(t, err)
	bills.LimitTrials(quota)
	quota.LeaveOutPaidCalls(bills)
	ctx := t.Context()

	const paid, own = 12_000_000, 3_000_000
	for _, tc := range []struct {
		name     string
		sub      *billing.Subscription
		credits  int64
		ownLimit int64
		used     int64
	}{
		{name: "team", sub: &billing.Subscription{Plan: billing.PlanTeam, Status: "active", SeatCount: 5}, credits: 15_000_000, used: own},
		{name: "team-without-credits", sub: &billing.Subscription{Plan: billing.PlanTeam, Status: "active", SeatCount: 5, StripeSubscriptionID: "sub_1"}, used: paid + own},
		{name: "team-with-a-limit", sub: &billing.Subscription{Plan: billing.PlanTeam, Status: "active", SeatCount: 5}, credits: 15_000_000, ownLimit: 30_000_000, used: paid + own},
		{name: "trial", sub: &billing.Subscription{Plan: billing.PlanTeam, Status: "trialing", SeatCount: 1}, credits: billing.FreeTrialGrantCredits, used: own},
		{name: "enterprise", sub: &billing.Subscription{Plan: billing.PlanEnterprise, Status: "active", SeatCount: 1}, credits: 1_000, used: paid + own},
		{name: "no-plan", used: paid + own},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := "ws-" + tc.name
			storekeytest.Workspace(t, db, ws, tc.name)
			if tc.sub != nil {
				tc.sub.WorkspaceID = ws
				require.NoError(t, bills.UpsertSubscription(ctx, tc.sub))
			}
			if tc.credits > 0 {
				_, err := bills.GrantTrialCredits(ctx, ws, tc.credits)
				require.NoError(t, err)
			}
			limit := DefaultMonthlyQuota
			if tc.ownLimit > 0 {
				limit = tc.ownLimit
				_, err := db.ExecContext(ctx, `INSERT INTO ai_quotas (workspace_slug, monthly_limit) VALUES ($1, $2)`, tc.name, limit)
				require.NoError(t, err)
			}
			for tokens, noCredits := range map[int]bool{paid: false, own: true} {
				require.NoError(t, quota.RecordUsage(ctx, AIUsageRecord{WorkspaceID: ws, ProjectID: "p", Model: "m", TotalTokens: tokens, NoCredits: noCredits}))
			}

			remaining, err := quota.CheckQuota(ctx, ws)
			require.NoError(t, err)
			assert.Equal(t, limit-tc.used, remaining)
			summary, err := quota.GetUsageSummary(ctx, ws)
			require.NoError(t, err)
			assert.Equal(t, tc.used, summary.UsedTokens)
			assert.Equal(t, remaining, summary.RemainingTokens)
			_, outcome, err := quota.ReserveQuota(ctx, ws, "job", 1_000)
			require.NoError(t, err)
			assert.Equal(t, remaining < 1_000, outcome == QuotaExhausted, "outcome %d", outcome)

			now := time.Now().UTC()
			report, err := quota.UsageReport(ctx, UsageQuery{From: now.Add(-time.Hour), To: now.Add(time.Hour), Workspace: tc.name, Bucket: "hour", Split: "model", Now: now})
			require.NoError(t, err)
			assert.Equal(t, []WorkspaceQuota{{Workspace: tc.name, UsedTokens: tc.used, MonthlyLimit: limit}}, report.Quotas)
			assert.Equal(t, int64(paid+own), report.Totals.TotalTokens, "the usage itself has every call")
		})
	}

	// Projects that nobody has claimed have no workspace, and share one limit.
	require.NoError(t, quota.RecordUsage(ctx, AIUsageRecord{ProjectID: "p", Model: "m", TotalTokens: 700}))
	remaining, err := quota.CheckQuota(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, DefaultMonthlyQuota-700, remaining)

	// The report lists the workspace with the most counted tokens first.
	now := time.Now().UTC()
	report, err := quota.UsageReport(ctx, UsageQuery{From: now.Add(-time.Hour), To: now.Add(time.Hour), Bucket: "hour", Split: "model", Now: now})
	require.NoError(t, err)
	var used []int64
	for _, q := range report.Quotas {
		used = append(used, q.UsedTokens)
	}
	assert.IsNonIncreasing(t, used)
}

// A team that has used more than the default ceiling goes on while it has credits. On
// a key of its own, the ceiling stops its work.
func TestMonthlyCeiling_ATeamWithManySeats(t *testing.T) {
	f := newBillingWorkerFixture(t)
	f.quota.LeaveOutPaidCalls(f.billing)
	storekeytest.Workspace(t, f.db, "ws-team", "acme-ws-team")
	require.NoError(t, f.billing.UpsertSubscription(t.Context(), &billing.Subscription{
		WorkspaceID: "ws-team", Plan: billing.PlanTeam, Status: "active", SeatCount: 5,
	}))
	_, err := f.billing.GrantTrialCredits(t.Context(), "ws-team", 15_000_000)
	require.NoError(t, err)
	record := func(noCredits bool) {
		require.NoError(t, f.quota.RecordUsage(t.Context(), AIUsageRecord{
			WorkspaceID: "ws-team", ProjectID: f.projectID, Model: "demo", TotalTokens: int(DefaultMonthlyQuota), NoCredits: noCredits,
		}))
	}
	run := func(locale, providerConfigID string) (*TranslationJob, error) {
		job := creditJob(f, "job-"+locale, "ws-team", providerConfigID)
		job.TargetLocale = locale
		return runThroughWorker(t, f, job)
	}

	record(false)
	for locale, key := range map[string]string{"fr": "platform", "de": "cfg-1"} {
		job, err := run(locale, key)
		require.NoError(t, err, locale)
		assert.Equal(t, StatusCompleted, job.Status, locale)
	}
	record(true)
	job, err := run("es", "cfg-1")
	require.ErrorIs(t, err, resilience.ErrUsageLimit)
	assert.Zero(t, job.DoneBlocks)
}
