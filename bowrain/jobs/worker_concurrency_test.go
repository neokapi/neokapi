package jobs

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// burstFixture queues n drafting jobs, one per item, on a worker whose model
// takes a moment to answer.
func burstFixture(t *testing.T, n int) (*billingWorkerFixture, *ChannelQueue, []string) {
	t.Helper()
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	f.deps.Platform = &PlatformProviderConfig{Provider: "pseudo-ai", BaseURL: "latency=fast&seed=11"}
	require.NoError(t, f.billing.GrantCredits(ctx, "ws-burst", 50_000_000, billing.SourcePlan))
	q := NewChannelQueue(n + 8)
	f.deps.Queue = q
	ids := make([]string, 0, n)
	for i := range n {
		item := fmt.Sprintf("burst-%02d.json", i)
		f.seedChunkedItem(t, item, 6)
		job := f.chunkedJob(fmt.Sprintf("job-burst-%02d", i), "ws-burst", item)
		require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
		require.NoError(t, q.Enqueue(ctx, job.ID))
		ids = append(ids, job.ID)
	}
	return f, q, ids
}

// statusCounts reads how many of the burst's jobs are in each status.
func statusCounts(t *testing.T, f *billingWorkerFixture) map[JobStatus]int {
	t.Helper()
	rows, err := f.db.QueryContext(t.Context(),
		`SELECT status, count(*) FROM translation_jobs WHERE id LIKE 'job-burst-%' GROUP BY status`)
	require.NoError(t, err)
	defer rows.Close()
	out := map[JobStatus]int{}
	for rows.Next() {
		var s JobStatus
		var n int
		require.NoError(t, rows.Scan(&s, &n))
		out[s] = n
	}
	require.NoError(t, rows.Err())
	return out
}

// A worker runs its jobs side by side, never more than its concurrency, and
// every one of them completes.
func TestWorker_RunsJobsSideBySide(t *testing.T) {
	f, _, ids := burstFixture(t, 12)
	f.deps.Concurrency = 4

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- RunWorkerWithDeps(ctx, f.deps) }()

	peak := 0
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		c := statusCounts(t, f)
		peak = max(peak, c[StatusProcessing])
		if c[StatusCompleted] == len(ids) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	c := statusCounts(t, f)
	assert.Equal(t, len(ids), c[StatusCompleted], "every job completes: %v", c)
	assert.LessOrEqual(t, peak, 4, "never more jobs at once than the worker's concurrency")
	assert.GreaterOrEqual(t, peak, 2, "the jobs ran side by side")
}

// Shutdown in the middle of a burst stops taking jobs, lets the ones in
// flight finish, and leaves the rest queued: nothing is failed or stranded.
func TestWorker_ShutdownDuringABurstDrains(t *testing.T) {
	f, _, ids := burstFixture(t, 16)
	f.deps.Concurrency = 4
	f.deps.DrainGrace = time.Minute

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- RunWorkerWithDeps(ctx, f.deps) }()

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		c := statusCounts(t, f)
		if c[StatusProcessing] >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(60 * time.Second):
		t.Fatal("the worker did not drain")
	}

	c := statusCounts(t, f)
	assert.Zero(t, c[StatusProcessing], "no job is left mid-run: %v", c)
	assert.Zero(t, c[StatusFailed], "no job is failed by the shutdown: %v", c)
	assert.Equal(t, len(ids), c[StatusCompleted]+c[StatusQueued], "%v", c)
	assert.Positive(t, c[StatusQueued], "jobs not yet taken stay queued for the next worker: %v", c)
}
