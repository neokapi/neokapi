package jobs

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
)

// scanHarness is an extraction worker over real stores: the content, the
// extraction jobs and the usage limit on PostgreSQL, the in-process queue,
// and the fake model that counts what it is sent.
type scanHarness struct {
	content   bstore.ContentStore
	projectID string
	jobs      ExtractionJobStore
	quota     *QuotaStoreDB
	queue     *ChannelQueue
	model     *extractionModel
	deps      *ExtractionWorkerDeps
}

const scanWorkspace = "ws-scan"

func newScanHarness(t *testing.T, blocks int) *scanHarness {
	t.Helper()
	db := pgtest.NewTestDB(t)
	cs, projectID := newExtractionFixtureOn(t, db, blocks)
	js, err := NewExtractionJobStore(db)
	require.NoError(t, err)
	qs, err := NewQuotaStore(db)
	require.NoError(t, err)
	storekeytest.Workspace(t, db, "ws-1", scanWorkspace)
	queue := NewChannelQueue(64)
	t.Cleanup(func() { _ = queue.Close() })
	srv, spent := newExtractionModel(t)
	return &scanHarness{
		content: cs, projectID: projectID, jobs: js, quota: qs, queue: queue, model: spent,
		deps: &ExtractionWorkerDeps{
			ExtractionJobStore: js,
			ContentStore:       cs,
			Queue:              queue,
			QuotaStore:         qs,
			Platform: &PlatformProviderConfig{
				Provider: "openai", APIKey: "k", Model: "test-model", BaseURL: srv.URL,
			},
		},
	}
}

// request asks for an extraction of the fixture's file, as a push does.
func (h *scanHarness) request(t *testing.T, pushID string) *ExtractionJob {
	t.Helper()
	job := &ExtractionJob{
		ID: id.New(), WorkspaceSlug: scanWorkspace, WorkspaceID: "ws-1", ProjectID: h.projectID,
		ItemName: "en.json", Locale: "en", PushID: pushID, Status: ExtractionStatusQueued,
	}
	require.NoError(t, h.jobs.CreateExtractionJob(t.Context(), job))
	return job
}

// run processes every job id the queue holds now, and what those runs
// enqueue in turn.
func (h *scanHarness) run(t *testing.T) {
	t.Helper()
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		jobID, ack, _, err := h.queue.Dequeue(ctx)
		cancel()
		if err != nil {
			return
		}
		ack()
		// A job refused for the usage limit returns its failure; the tests
		// read the outcome from the job rows and the model's counts.
		if err := processExtractionJob(t.Context(), h.deps, jobID); err != nil {
			t.Logf("job %s: %v", jobID, err)
		}
	}
}

// sent is the number of block extractions the model has been asked for.
func (h *scanHarness) sent() int {
	h.model.mu.Lock()
	defer h.model.mu.Unlock()
	n := 0
	for _, count := range h.model.perBlock {
		n += count
	}
	return n
}

func (h *scanHarness) statuses(t *testing.T) map[ExtractionJobStatus]int {
	t.Helper()
	store, ok := h.jobs.(*extractionJobStore)
	require.True(t, ok)
	rows, err := store.db.QueryContext(t.Context(),
		`SELECT status, COUNT(*) FROM extraction_jobs WHERE project_id = $1 GROUP BY status`, h.projectID)
	require.NoError(t, err)
	defer rows.Close()
	out := map[ExtractionJobStatus]int{}
	for rows.Next() {
		var status string
		var n int
		require.NoError(t, rows.Scan(&status, &n))
		out[ExtractionJobStatus(status)] = n
	}
	require.NoError(t, rows.Err())
	return out
}

// rewriteBlock stores the fixture's file again with block i's text replaced.
func (h *scanHarness) rewriteBlock(t *testing.T, blocks, i int, text string) {
	t.Helper()
	bs := make([]*model.Block, 0, blocks)
	for n := range blocks {
		b := &model.Block{ID: fmt.Sprintf("b%03d", n), Translatable: true}
		b.SetSourceText(fmt.Sprintf("Acme widget number %d.", n))
		if n == i {
			b.SetSourceText(text)
		}
		bs = append(bs, b)
	}
	require.NoError(t, h.content.StoreBlocksForItem(t.Context(), h.projectID, "main", "en.json", bs))
}

// Requests for a file that arrive together, or while one is waiting, are one
// queued job: the job reads the file when it runs, so it covers all of them.
func TestCreateExtractionJob_RequestsForAFileJoinOneQueuedJob(t *testing.T) {
	h := newScanHarness(t, 1)

	const racers = 16
	ids := make(chan string, racers)
	for n := range racers {
		go func() {
			job := &ExtractionJob{
				ID: id.New(), WorkspaceSlug: scanWorkspace, WorkspaceID: "ws-1", ProjectID: h.projectID,
				ItemName: "en.json", Locale: "en", PushID: fmt.Sprintf("push-%d", n),
			}
			if err := h.jobs.CreateExtractionJob(context.Background(), job); err != nil {
				ids <- "error: " + err.Error()
				return
			}
			ids <- job.ID
		}()
	}
	seen := map[string]bool{}
	for range racers {
		seen[<-ids] = true
	}
	assert.Len(t, seen, 1, "every request names the same job: %v", seen)
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusQueued: 1}, h.statuses(t))

	// Another locale of the same file is its own job.
	other := &ExtractionJob{
		ID: id.New(), WorkspaceSlug: scanWorkspace, WorkspaceID: "ws-1", ProjectID: h.projectID,
		ItemName: "en.json", Locale: "nb",
	}
	require.NoError(t, h.jobs.CreateExtractionJob(t.Context(), other))
	assert.NotContains(t, seen, other.ID)
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusQueued: 2}, h.statuses(t))
}

// The newest request owns the joined job, so the push that asked last is the
// one that waits for it.
func TestCreateExtractionJob_TheNewestRequestOwnsTheJob(t *testing.T) {
	h := newScanHarness(t, 1)
	first := h.request(t, "push-1")
	second := h.request(t, "push-2")
	require.Equal(t, first.ID, second.ID)

	job, err := h.jobs.GetExtractionJob(t.Context(), first.ID)
	require.NoError(t, err)
	assert.Equal(t, "push-2", job.PushID)
	gone, err := h.jobs.ListByPushID(t.Context(), "push-1")
	require.NoError(t, err)
	assert.Empty(t, gone, "the older push no longer waits for the job")
}

// A database that queued a file twice before version 6 keeps the newest job
// and closes the others as superseded, so the index the version adds builds.
func TestExtractionMigration6_KeepsTheNewestQueuedJobOfAFile(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	_, err := NewExtractionJobStore(db)
	require.NoError(t, err)
	// Back to version 5: the index goes, the ledger forgets 6, and the file
	// is queued three times.
	_, err = db.ExecContext(ctx, `DROP INDEX idx_extraction_jobs_queued_once;
		DELETE FROM extraction_schema_migrations WHERE version >= 6`)
	require.NoError(t, err)
	for n, at := range []string{"2026-12-01T00:00:00Z", "2026-12-02T00:00:00Z", "2026-12-03T00:00:00Z"} {
		_, err := db.ExecContext(ctx,
			`INSERT INTO extraction_jobs (id, workspace_slug, project_id, item_name, locale, status, created_at, updated_at)
			 VALUES ($1, 'ws', 'p', 'a.md', 'en', 'queued', $2, $2)`, fmt.Sprintf("job-%d", n), at)
		require.NoError(t, err)
	}

	store, err := NewExtractionJobStore(db)
	require.NoError(t, err)
	for n, want := range []ExtractionJobStatus{ExtractionStatusCompleted, ExtractionStatusCompleted, ExtractionStatusQueued} {
		job, err := store.GetExtractionJob(ctx, fmt.Sprintf("job-%d", n))
		require.NoError(t, err)
		assert.Equal(t, want, job.Status, "job-%d", n)
	}
	// Applying the version again changes nothing.
	_, err = db.ExecContext(ctx, `DELETE FROM extraction_schema_migrations WHERE version >= 6`)
	require.NoError(t, err)
	_, err = NewExtractionJobStore(db)
	require.NoError(t, err)
}

// Two requests for one file, enqueued twice, are one scan.
func TestExtractionWorker_TwoRequestsForAFileAreOneScan(t *testing.T) {
	h := newScanHarness(t, 20)
	a := h.request(t, "push-1")
	b := h.request(t, "push-2")
	require.NoError(t, h.queue.Enqueue(t.Context(), a.ID))
	require.NoError(t, h.queue.Enqueue(t.Context(), b.ID))

	h.run(t)

	assert.Equal(t, 20, h.sent(), "each block is sent to the model once")
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusCompleted: 1}, h.statuses(t))
}

// A job of a file that is being extracted waits for that run: its claim is
// refused, and it is enqueued when the running job ends.
func TestExtractionWorker_AFileIsNotExtractedTwiceAtOnce(t *testing.T) {
	h := newScanHarness(t, 5)
	ctx := t.Context()
	running := h.request(t, "push-1")
	claimed, epoch, err := h.jobs.ClaimExtractionJob(ctx, running.ID)
	require.NoError(t, err)
	require.True(t, claimed)

	waiting := h.request(t, "push-2")
	require.NotEqual(t, running.ID, waiting.ID, "a running job takes no new request")
	claimed, _, err = h.jobs.ClaimExtractionJob(ctx, waiting.ID)
	require.NoError(t, err)
	assert.False(t, claimed, "the file is being extracted")

	owner, err := h.jobs.CompleteExtractionJob(ctx, running.ID, epoch)
	require.NoError(t, err)
	require.True(t, owner)
	scans, ok := h.jobs.(ExtractionScanStore)
	require.True(t, ok)
	next, err := scans.QueuedExtractionOf(ctx, running)
	require.NoError(t, err)
	assert.Equal(t, waiting.ID, next, "the waiting job is the one the ended run enqueues")
	claimed, _, err = h.jobs.ClaimExtractionJob(ctx, waiting.ID)
	require.NoError(t, err)
	assert.True(t, claimed, "the file is free once the run has ended")
}

// A run that fails transiently while another job of its file is queued is
// closed as superseded rather than queued beside it.
func TestExtractionStore_RetryOfACoveredJobIsSuperseded(t *testing.T) {
	h := newScanHarness(t, 1)
	ctx := t.Context()
	running := h.request(t, "push-1")
	claimed, epoch, err := h.jobs.ClaimExtractionJob(ctx, running.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	waiting := h.request(t, "push-2")

	retry, err := h.jobs.RetryOrFail(ctx, running.ID, epoch, 5, "provider 503")
	require.NoError(t, err)
	assert.False(t, retry)
	job, err := h.jobs.GetExtractionJob(ctx, running.ID)
	require.NoError(t, err)
	assert.Equal(t, ExtractionStatusCompleted, job.Status)
	assert.Equal(t, supersededExtraction, job.Error)
	job, err = h.jobs.GetExtractionJob(ctx, waiting.ID)
	require.NoError(t, err)
	assert.Equal(t, ExtractionStatusQueued, job.Status)
}

// A second extraction of a file whose text has not changed makes no model
// call, and says how many blocks it skipped. A block whose text changes is
// the one block read again.
func TestExtractionWorker_ScansUnchangedContentOnce(t *testing.T) {
	h := newScanHarness(t, 30)

	first := h.request(t, "push-1")
	require.NoError(t, h.queue.Enqueue(t.Context(), first.ID))
	h.run(t)
	require.Equal(t, 30, h.sent())

	second := h.request(t, "push-2")
	require.NotEqual(t, first.ID, second.ID)
	require.NoError(t, h.queue.Enqueue(t.Context(), second.ID))
	h.run(t)
	assert.Equal(t, 30, h.sent(), "unchanged content makes no model call")
	job, err := h.jobs.GetExtractionJob(t.Context(), second.ID)
	require.NoError(t, err)
	assert.Equal(t, ExtractionStatusCompleted, job.Status)
	assert.Equal(t, 30, job.SkippedBlocks)
	assert.Equal(t, 30, job.DoneBlocks)

	h.rewriteBlock(t, 30, 7, "Acme widget, rewritten.")
	third := h.request(t, "push-3")
	require.NoError(t, h.queue.Enqueue(t.Context(), third.ID))
	h.run(t)
	assert.Equal(t, 31, h.sent(), "only the changed block is read again")
	job, err = h.jobs.GetExtractionJob(t.Context(), third.ID)
	require.NoError(t, err)
	assert.Equal(t, 29, job.SkippedBlocks)
}

// While the workspace is over its AI usage limit, requests for a file are
// held once, and a job that was already queued is held rather than run. When
// the limit returns, the releaser queues one job, which reads the file as it
// is then.
func TestExtractionWorker_OverTheLimitOneScanOfCurrentContentWhenItReturns(t *testing.T) {
	h := newScanHarness(t, 10)
	ctx := t.Context()
	queued := h.request(t, "push-1")
	require.NoError(t, h.queue.Enqueue(ctx, queued.ID))

	require.NoError(t, h.quota.RecordUsage(ctx, AIUsageRecord{
		WorkspaceID: "ws-1", ProjectID: h.projectID, Model: "test",
		Operation: "translate", TotalTokens: int(DefaultMonthlyQuota),
	}))
	h.run(t)
	assert.Zero(t, h.sent(), "nothing runs over the limit")
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusFailed: 1, ExtractionStatusHeld: 1}, h.statuses(t),
		"the queued job is dropped and its file held")

	holder, ok := h.jobs.(HeldExtractionStore)
	require.True(t, ok)
	for range 3 {
		_, err := holder.HoldExtractionJob(ctx, &ExtractionJob{
			ID: id.New(), WorkspaceSlug: scanWorkspace, WorkspaceID: "ws-1", ProjectID: h.projectID,
			ItemName: "en.json", Locale: "en",
		})
		require.NoError(t, err)
	}
	assert.Equal(t, 1, h.statuses(t)[ExtractionStatusHeld], "the file is held once")

	// The file changes while it is held.
	h.rewriteBlock(t, 10, 3, "Acme widget, changed while held.")

	store, ok := h.jobs.(*extractionJobStore)
	require.True(t, ok)
	_, err := store.db.ExecContext(ctx, `DELETE FROM ai_usage WHERE workspace_slug = $1`, scanWorkspace)
	require.NoError(t, err)
	releaser := NewHeldExtractionReleaser(h.jobs, h.quota, nil, nil, h.queue, 0)
	require.NotNil(t, releaser)
	n, err := releaser.ReleaseOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "one job for the file")

	h.run(t)
	assert.Equal(t, 10, h.sent(), "one scan, each block once")
	assert.Zero(t, h.statuses(t)[ExtractionStatusHeld])
	assert.Zero(t, h.statuses(t)[ExtractionStatusQueued])

	stored, err := h.content.GetBlocks(ctx, bstore.BlockQuery{
		ProjectID: h.projectID, Stream: "main", ItemName: "en.json",
	})
	require.NoError(t, err)
	var changed string
	for _, sb := range stored {
		if sb.Block.SourceText() == "Acme widget, changed while held." {
			changed = sb.Block.ID
		}
	}
	require.NotEmpty(t, changed)
	h.model.mu.Lock()
	defer h.model.mu.Unlock()
	assert.Equal(t, 1, h.model.perBlock[changed], "the scan read the file as it was when it ran")
}

// A job that reaches its token budget stores what it read and holds the file;
// the next job reads the blocks it did not.
func TestExtractionWorker_AJobStopsAtItsTokenBudget(t *testing.T) {
	h := newScanHarness(t, 120)
	h.deps.ScanTokenBudget = 1
	ctx := t.Context()

	first := h.request(t, "push-1")
	require.NoError(t, h.queue.Enqueue(ctx, first.ID))
	h.run(t)
	assert.Equal(t, 50, h.sent(), "one chunk, then the budget is spent")
	assert.Equal(t, 1, h.statuses(t)[ExtractionStatusHeld], "the rest of the file is held")

	releaser := NewHeldExtractionReleaser(h.jobs, h.quota, nil, nil, h.queue, 0)
	_, err := releaser.ReleaseOnce(ctx)
	require.NoError(t, err)
	h.run(t)
	assert.Equal(t, 100, h.sent(), "the next job reads the next chunk")
	h.model.mu.Lock()
	for blockID, count := range h.model.perBlock {
		assert.Equal(t, 1, count, "block %s was read twice", blockID)
	}
	h.model.mu.Unlock()
}
