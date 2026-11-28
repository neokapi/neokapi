package server

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

// logBuffer collects the default logger's lines while a test runs.
type logBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// autoExtractHarness is a server with the stores auto-extract uses, all on one
// PostgreSQL database, and the in-process job queue.
type autoExtractHarness struct {
	s     *Server
	db    *storage.PgDB
	jobs  jobs.ExtractionJobStore
	queue *jobs.ChannelQueue
	logs  *logBuffer
}

const (
	autoExtractProject   = "p-extract"
	autoExtractWorkspace = "acme"
)

func newAutoExtractHarness(t *testing.T) *autoExtractHarness {
	t.Helper()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	js, err := jobs.NewExtractionJobStore(db)
	require.NoError(t, err)
	qs, err := jobs.NewQuotaStore(db)
	require.NoError(t, err)
	queue := jobs.NewChannelQueue(64)
	t.Cleanup(func() { _ = queue.Close() })
	require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{
		ID: autoExtractProject, Name: "Extract", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "ws-1",
	}))

	logs := &logBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return &autoExtractHarness{
		s:  &Server{ContentStore: cs, ExtractionJobStore: js, ExtractionQueue: queue, QuotaStore: qs},
		db: db, jobs: js, queue: queue, logs: logs,
	}
}

// spendQuota records usage that takes the workspace to its monthly limit.
func (h *autoExtractHarness) spendQuota(t *testing.T) {
	t.Helper()
	require.NoError(t, h.s.QuotaStore.RecordUsage(t.Context(), jobs.AIUsageRecord{
		WorkspaceSlug: autoExtractWorkspace, WorkspaceID: "ws-1", ProjectID: autoExtractProject,
		Model: "test", Operation: "translate", TotalTokens: int(jobs.DefaultMonthlyQuota),
	}))
}

// restoreQuota removes the workspace's recorded usage, as a new month does.
func (h *autoExtractHarness) restoreQuota(t *testing.T) {
	t.Helper()
	_, err := h.db.ExecContext(t.Context(), `DELETE FROM ai_usage WHERE workspace_slug = $1`, autoExtractWorkspace)
	require.NoError(t, err)
}

// statuses counts the project's extraction jobs by status.
func (h *autoExtractHarness) statuses(t *testing.T) map[string]int {
	t.Helper()
	rows, err := h.db.QueryContext(t.Context(),
		`SELECT status, COUNT(*) FROM extraction_jobs WHERE project_id = $1 GROUP BY status`, autoExtractProject)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		require.NoError(t, rows.Scan(&status, &n))
		out[status] = n
	}
	require.NoError(t, rows.Err())
	return out
}

// drain takes every job id the queue holds now.
func (h *autoExtractHarness) drain(t *testing.T) []string {
	t.Helper()
	var ids []string
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		id, ack, _, err := h.queue.Dequeue(ctx)
		cancel()
		if err != nil {
			return ids
		}
		ack()
		ids = append(ids, id)
	}
}

// A workspace over its AI usage limit got one extraction job for each pushed
// file. The worker refused each on arrival, and each refusal was recorded and
// announced as a failure. The trigger now refuses once: it enqueues nothing,
// says how many files it skipped in one line, and holds one record for each
// file so the work is done when the limit allows it again.
func TestAutoExtractSkipsAWorkspaceOverItsUsageLimit(t *testing.T) {
	h := newAutoExtractHarness(t)
	h.spendQuota(t)
	files := []string{"docs/a.md", "docs/b.md", "docs/c.md"}

	h.s.triggerAutoExtract(t.Context(), autoExtractProject, files, "push-1", autoExtractWorkspace, "")

	assert.Empty(t, h.drain(t), "no job is enqueued for a workspace over its limit")
	assert.Equal(t, map[string]int{"held": 3}, h.statuses(t), "each file is held, and none is queued, failed or completed")
	out := h.logs.String()
	assert.Equal(t, 1, strings.Count(out, "extraction jobs: skipped, workspace over its AI usage limit"), out)
	assert.Contains(t, out, "skipped=3")

	// The next push of the same files, while the limit still holds, adds
	// nothing: a file is held once.
	h.s.triggerAutoExtract(t.Context(), autoExtractProject, files, "push-2", autoExtractWorkspace, "")

	assert.Empty(t, h.drain(t))
	assert.Equal(t, map[string]int{"held": 3}, h.statuses(t))
	assert.Equal(t, 2, strings.Count(h.logs.String(), "extraction jobs: skipped, workspace over its AI usage limit"))
}

// Once the limit allows it again, the next push releases what was held: each
// held file gets its job, a file the push carries too gets one job and not
// two, and nothing stays held.
func TestAutoExtractReleasesHeldFilesWhenTheLimitReturns(t *testing.T) {
	h := newAutoExtractHarness(t)
	h.spendQuota(t)
	h.s.triggerAutoExtract(t.Context(), autoExtractProject,
		[]string{"docs/a.md", "docs/b.md", "docs/c.md"}, "push-1", autoExtractWorkspace, "")
	require.Empty(t, h.drain(t))

	h.restoreQuota(t)
	h.s.triggerAutoExtract(t.Context(), autoExtractProject,
		[]string{"docs/c.md", "docs/d.md"}, "push-2", autoExtractWorkspace, "")

	ids := h.drain(t)
	require.Len(t, ids, 4, "three held files and one new one, each enqueued once")
	assert.Equal(t, map[string]int{"queued": 4}, h.statuses(t))
	var items []string
	for _, id := range ids {
		job, err := h.jobs.GetExtractionJob(t.Context(), id)
		require.NoError(t, err)
		assert.Equal(t, "push-2", job.PushID, "a released job belongs to the push that released it")
		items = append(items, job.ItemName)
	}
	assert.ElementsMatch(t, []string{"docs/a.md", "docs/b.md", "docs/c.md", "docs/d.md"}, items)
}
