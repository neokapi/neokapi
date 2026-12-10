package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// The AI usage route reads the range its parameters name, picks hours for a
// day and days for a week, and refuses a range or split it does not know.
func TestHandleAdminAIUsage(t *testing.T) {
	db := pgtest.NewTestDB(t)
	quota, err := jobs.NewQuotaStore(db)
	require.NoError(t, err)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	aiUsageNow = func() time.Time { return now }
	t.Cleanup(func() { aiUsageNow = time.Now })
	for _, at := range []time.Time{now.Add(-2 * time.Hour), now.Add(-3 * 24 * time.Hour)} {
		_, err := db.ExecContext(t.Context(), `INSERT INTO ai_usage
			(workspace_slug, project_id, job_id, model, operation, prompt_tokens, output_tokens, total_tokens, created_at)
			VALUES ('hq', 'p1', 'job-a', 'm1', 'entity_extract', 90, 10, 100, $1)`, at)
		require.NoError(t, err)
	}
	s := &Server{QuotaStore: quota}

	get := func(query string) (int, jobs.UsageReport) {
		t.Helper()
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/api/admin/ai-usage?"+query, nil), rec)
		require.NoError(t, s.HandleAdminAIUsage(c))
		var r jobs.UsageReport
		if rec.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &r))
		}
		return rec.Code, r
	}

	status, r := get("")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "hour", r.Bucket)
	assert.Equal(t, "operation", r.Split)
	assert.Equal(t, int64(100), r.Totals.TotalTokens, "the last day")
	assert.Equal(t, int64(200), r.Quotas[0].UsedTokens, "the month so far")

	status, r = get("range=7d&split=model&workspace=hq")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "day", r.Bucket)
	assert.Equal(t, int64(200), r.Totals.TotalTokens)
	assert.Equal(t, "m1", r.Series[0].Key)

	for _, bad := range []string{"range=1y", "split=user", "from=yesterday", "bucket=week", "from=2026-10-01T00:00:00Z"} {
		status, _ := get(bad)
		assert.Equal(t, http.StatusBadRequest, status, bad)
	}

	status, _ = (func() (int, jobs.UsageReport) {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/api/admin/ai-usage", nil), rec)
		require.NoError(t, (&Server{}).HandleAdminAIUsage(c))
		return rec.Code, jobs.UsageReport{}
	})()
	assert.Equal(t, http.StatusServiceUnavailable, status, "without usage tracking")
}
