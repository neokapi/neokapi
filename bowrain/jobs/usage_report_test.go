package jobs

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// A usage report buckets the range's calls by hour or day and splits them,
// sums them, ranks the jobs that used the most tokens, and sets each
// workspace's month to date against its quota. Rows outside the range, or of
// another workspace when one is named, are not counted.
func TestUsageReport(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	quota, err := NewQuotaStore(db)
	require.NoError(t, err)

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	insert := func(ws, project, job, model, op string, prompt, output int, at time.Time) {
		t.Helper()
		_, err := db.ExecContext(ctx, `INSERT INTO ai_usage
			(workspace_slug, project_id, job_id, model, operation, prompt_tokens, output_tokens, total_tokens, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, ws, project, job, model, op, prompt, output, prompt+output, at)
		require.NoError(t, err)
	}
	h := func(n int) time.Time { return now.Add(time.Duration(-n) * time.Hour) }
	insert("hq", "p1", "job-a", "m1", "entity_extract", 900, 100, h(3))
	insert("hq", "p1", "job-a", "m1", "entity_extract", 800, 200, h(2).Add(10*time.Minute))
	insert("hq", "p2", "job-b", "m2", "translate", 50, 50, h(2))
	insert("other", "p9", "job-c", "m1", "translate", 10, 10, h(1))
	insert("hq", "p1", "job-old", "m1", "translate", 5000, 0, now.Add(-72*time.Hour)) // before the range
	_, err = db.ExecContext(ctx, `INSERT INTO ai_quotas (workspace_slug, monthly_limit) VALUES ('hq', 30000000)`)
	require.NoError(t, err)

	r, err := quota.UsageReport(ctx, UsageQuery{From: now.Add(-24 * time.Hour), To: now, Bucket: "hour", Split: "operation", Now: now})
	require.NoError(t, err)
	assert.Equal(t, UsageTotals{Calls: 4, PromptTokens: 1760, OutputTokens: 360, TotalTokens: 2120}, r.Totals)
	require.Len(t, r.Series, 4, "three hours, two operations in one of them")
	assert.Equal(t, h(3), r.Series[0].At)
	assert.Equal(t, "entity_extract", r.Series[0].Key)
	assert.Equal(t, UsageTotals{Calls: 1, PromptTokens: 900, OutputTokens: 100, TotalTokens: 1000}, r.Series[0].UsageTotals)
	assert.Equal(t, h(2), r.Series[1].At, "a call ten minutes into an hour falls in that hour")
	assert.Equal(t, "entity_extract", r.Series[1].Key)

	require.Len(t, r.Jobs, 3)
	assert.Equal(t, "job-a", r.Jobs[0].JobID, "the job that used the most tokens leads")
	assert.Equal(t, int64(2000), r.Jobs[0].TotalTokens)
	assert.Equal(t, int64(2), r.Jobs[0].Calls)
	assert.Equal(t, h(3), r.Jobs[0].FirstCall)
	assert.Equal(t, h(2).Add(10*time.Minute), r.Jobs[0].LastCall)

	assert.Equal(t, []WorkspaceQuota{
		{Workspace: "hq", UsedTokens: 7100, MonthlyLimit: 30000000},
		{Workspace: "other", UsedTokens: 20, MonthlyLimit: DefaultMonthlyQuota},
	}, r.Quotas, "month to date counts the whole month, against ai_quotas or the default")

	r, err = quota.UsageReport(ctx, UsageQuery{From: now.Add(-24 * time.Hour), To: now, Workspace: "other", Bucket: "day", Split: "project", Now: now})
	require.NoError(t, err)
	assert.Equal(t, int64(20), r.Totals.TotalTokens, "one workspace")
	require.Len(t, r.Series, 1)
	assert.Equal(t, "p9", r.Series[0].Key)
	assert.Equal(t, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), r.Series[0].At)
	require.Len(t, r.Quotas, 1)

	for _, bad := range []UsageQuery{
		{From: now.Add(-time.Hour), To: now, Bucket: "hour", Split: "workspace_slug; DROP TABLE ai_usage"},
		{From: now.Add(-time.Hour), To: now, Bucket: "week", Split: "model"},
		{From: now, To: now.Add(-time.Hour), Bucket: "hour", Split: "model"},
		{From: now.Add(-40 * 24 * time.Hour), To: now, Bucket: "day", Split: "model"},
	} {
		_, err := quota.UsageReport(ctx, bad)
		require.Error(t, err)
	}
}

// The range read across every workspace has an index to use.
func TestUsageReport_RangeReadUsesAnIndex(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	_, err := NewQuotaStore(db)
	require.NoError(t, err)
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(ctx, `SET enable_seqscan = off`)
	require.NoError(t, err)
	rows, err := conn.QueryContext(ctx, `EXPLAIN SELECT COUNT(*) FROM ai_usage
		WHERE created_at >= now() - interval '1 day' AND created_at < now() AND ('' = '' OR workspace_slug = '')`)
	require.NoError(t, err)
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan = append(plan, line)
	}
	assert.Contains(t, strings.Join(plan, "\n"), "idx_ai_usage_created_at")
}
