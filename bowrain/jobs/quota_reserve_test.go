package jobs

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Jobs reserving at once share one remainder: the workspace never has more
// set aside and spent than its ceiling.
func TestReserveQuota_ConcurrentJobsCannotOverspend(t *testing.T) {
	db := pgtest.NewTestDB(t)
	qs, err := NewQuotaStore(db)
	require.NoError(t, err)
	ctx := t.Context()
	_, err = db.ExecContext(ctx, `INSERT INTO ai_quotas (workspace_slug, monthly_limit) VALUES ('capped', 10000)`)
	require.NoError(t, err)
	storekeytest.Workspace(t, db, "ws-capped", "capped")
	storekeytest.Workspace(t, db, "ws-other", "other")
	require.NoError(t, qs.RecordUsage(ctx, AIUsageRecord{WorkspaceID: "ws-capped", ProjectID: "p", Model: "m", TotalTokens: 2500}))

	var granted atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			_, outcome, err := qs.ReserveQuota(ctx, "ws-capped", "job", 1000)
			if err != nil {
				t.Errorf("reserve: %v", err) // require cannot stop the test from this goroutine
				return
			}
			if outcome == QuotaReserved {
				granted.Add(1)
			}
		})
	}
	wg.Wait()
	assert.EqualValues(t, 7, granted.Load(), "7,500 tokens remain, so seven reservations of 1,000 fit")

	// Another workspace is untouched by this one's reservations.
	_, outcome, err := qs.ReserveQuota(ctx, "ws-other", "job", 1000)
	require.NoError(t, err)
	assert.Equal(t, QuotaReserved, outcome)
}

// A released reservation counts only as the usage recorded for it.
func TestReserveQuota_ReleaseGivesTheRemainderBack(t *testing.T) {
	db := pgtest.NewTestDB(t)
	qs, err := NewQuotaStore(db)
	require.NoError(t, err)
	ctx := t.Context()
	_, err = db.ExecContext(ctx, `INSERT INTO ai_quotas (workspace_slug, monthly_limit) VALUES ('ws', 3000)`)
	require.NoError(t, err)
	storekeytest.Workspace(t, db, "ws-id", "ws")

	id, outcome, err := qs.ReserveQuota(ctx, "ws-id", "job-1", 2000)
	require.NoError(t, err)
	require.Equal(t, QuotaReserved, outcome)
	_, outcome, err = qs.ReserveQuota(ctx, "ws-id", "job-2", 2000)
	require.NoError(t, err)
	assert.Equal(t, QuotaHeld, outcome, "the first job holds 2,000 of 3,000; nothing is spent yet")
	_, outcome, err = qs.ReserveQuota(ctx, "ws-id", "job-3", 4000)
	require.NoError(t, err)
	assert.Equal(t, QuotaExhausted, outcome, "more than the ceiling is never covered")

	require.NoError(t, qs.RecordUsage(ctx, AIUsageRecord{WorkspaceID: "ws-id", ProjectID: "p", Model: "m", TotalTokens: 500}))
	require.NoError(t, qs.ReleaseQuota(ctx, id))
	_, outcome, err = qs.ReserveQuota(ctx, "ws-id", "job-2", 2000)
	require.NoError(t, err)
	assert.Equal(t, QuotaReserved, outcome, "500 spent, 2,500 left")
	_, outcome, err = qs.ReserveQuota(ctx, "ws-id", "job-4", 2600)
	require.NoError(t, err)
	assert.Equal(t, QuotaExhausted, outcome, "500 spent leaves 2,500")
}

// A reservation whose job died expires rather than holding the workspace.
func TestReserveQuota_ExpiredReservationsDoNotCount(t *testing.T) {
	db := pgtest.NewTestDB(t)
	qs, err := NewQuotaStore(db)
	require.NoError(t, err)
	ctx := t.Context()
	_, err = db.ExecContext(ctx, `INSERT INTO ai_quotas (workspace_slug, monthly_limit) VALUES ('ws', 1000)`)
	require.NoError(t, err)
	storekeytest.Workspace(t, db, "ws-id", "ws")
	_, err = db.ExecContext(ctx, `INSERT INTO ai_quota_reservations (workspace_slug, job_id, tokens, expires_at)
		VALUES ('ws', 'dead', 1000, NOW() - interval '1 minute')`)
	require.NoError(t, err)

	_, outcome, err := qs.ReserveQuota(ctx, "ws-id", "job", 1000)
	require.NoError(t, err)
	assert.Equal(t, QuotaReserved, outcome)
}

// heldThenFree answers QuotaHeld the first times, as while other jobs hold
// the remainder, then reserves.
type heldThenFree struct {
	QuotaStore
	held     int
	asked    int
	released []int64
}

func (q *heldThenFree) ReserveQuota(context.Context, string, string, int64) (int64, QuotaOutcome, error) {
	q.asked++
	if q.asked <= q.held {
		return 0, QuotaHeld, nil
	}
	return 42, QuotaReserved, nil
}

func (q *heldThenFree) ReleaseQuota(_ context.Context, id int64) error {
	q.released = append(q.released, id)
	return nil
}

// A chunk whose workspace's remainder is held by other jobs waits for it
// rather than failing the job.
func TestReserveChunkQuota_WaitsWhileOtherJobsHoldTheRemainder(t *testing.T) {
	q := &heldThenFree{held: 1}
	deps := &WorkerDeps{QuotaStore: q}
	r, err := reserveChunkQuota(t.Context(), deps, &TranslationJob{ID: "j", WorkspaceSlug: "ws"}, 100)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, 2, q.asked)
	r.release(t.Context())
	assert.Equal(t, []int64{42}, q.released)
}

// A draining job stops waiting when its context ends.
func TestReserveChunkQuota_WaitEndsWithTheContext(t *testing.T) {
	q := &heldThenFree{held: 1000}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := reserveChunkQuota(ctx, &WorkerDeps{QuotaStore: q}, &TranslationJob{ID: "j", WorkspaceSlug: "ws"}, 100)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// The reasoning tokens of a model are logged with the operation they were used
// for, since the usage table has no column for them.
func TestRecordUsage_LogsTheReasoningTokens(t *testing.T) {
	db := pgtest.NewTestDB(t)
	qs, err := NewQuotaStore(db)
	require.NoError(t, err)
	storekeytest.Workspace(t, db, "ws-id", "acme")
	logs := captureLogs(t)
	record := func(usage aiprovider.TokenUsage) {
		recordContextScanUsage(t.Context(), &ContextScanWorkerDeps{QuotaStore: qs},
			&ContextScanJob{ID: "scan-1", WorkspaceID: "ws-id"}, workspaceProvider{Model: "gpt-6.1-terra"}, usage, usage.TotalTokens())
	}
	record(aiprovider.TokenUsage{InputTokens: 700, OutputTokens: 300})
	assert.Empty(t, logs.String())
	record(aiprovider.TokenUsage{InputTokens: 700, OutputTokens: 300, ReasoningTokens: 250})
	assert.Contains(t, logs.String(), "operation=context_scan model=gpt-6.1-terra job_id=scan-1 output_tokens=300 reasoning_tokens=250")
}
