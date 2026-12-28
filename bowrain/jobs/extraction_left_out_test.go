package jobs

import (
	"fmt"
	"testing"

	bstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// store stores a file of texts in the harness's project. The file read again has
// the same block ids, as a reader gives it.
func (h *scanHarness) store(t *testing.T, name string, texts ...string) {
	t.Helper()
	blocks := make([]*model.Block, len(texts))
	for i, text := range texts {
		blocks[i] = &model.Block{ID: fmt.Sprintf("b%03d", i), Translatable: true}
		blocks[i].SetSourceText(text)
	}
	require.NoError(t, h.content.StoreBlocksForItem(t.Context(), h.projectID, "main", name, blocks))
}

// fileJob is what a sync of connector conn records or queues for a file.
func (h *scanHarness) fileJob(conn string) *ExtractionJob {
	return &ExtractionJob{
		WorkspaceSlug: scanWorkspace, WorkspaceID: "ws-1", ProjectID: h.projectID,
		Locale: "en", ConnectorID: conn, Status: ExtractionStatusQueued,
	}
}

func (h *scanHarness) leftOut(t *testing.T) LeftOutExtractionStore {
	t.Helper()
	store, ok := h.jobs.(LeftOutExtractionStore)
	require.True(t, ok)
	return store
}

// Files a sync left out wait until a person starts them. A file is recorded
// once however often a sync leaves it out, and no more are started than asked.
func TestLeftOutFiles_WaitUntilAPersonStartsThem(t *testing.T) {
	h := newScanHarness(t, 1)
	ctx := t.Context()
	h.store(t, "a.md", "Acme opens an office.")
	h.store(t, "b.md", "Acme closes an office.")
	store := h.leftOut(t)

	for range 2 {
		n, err := store.LeaveOut(ctx, h.fileJob("conn"), []string{"en.json", "a.md", "b.md"})
		require.NoError(t, err)
		assert.Equal(t, 3, n)
	}
	count := func(conn string) int {
		n, err := store.CountLeftOut(ctx, h.projectID, conn)
		require.NoError(t, err)
		return n
	}
	assert.Equal(t, 3, count("conn"))
	assert.Zero(t, count("another"))

	// Nothing starts them: not a sweep, and not the release of held files.
	held, ok := h.jobs.(HeldExtractionStore)
	require.True(t, ok)
	released, err := held.ReleaseHeldExtractionJobs(ctx, h.projectID, "push", "")
	require.NoError(t, err)
	assert.Empty(t, released)

	job := h.fileJob("conn")
	job.PushID = "started"
	queued, err := store.QueueLeftOut(ctx, job, 2)
	require.NoError(t, err)
	require.Len(t, queued, 2)
	assert.Equal(t, 1, count("conn"))
	for _, q := range queued {
		require.NoError(t, h.queue.Enqueue(ctx, q.ID))
	}
	h.run(t)
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusCompleted: 2, ExtractionStatusLeftOut: 1}, h.statuses(t))
	assert.Equal(t, 2, h.sent())

	queued, err = store.QueueLeftOut(ctx, job, 10)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	assert.Zero(t, count("conn"))
	queued, err = store.QueueLeftOut(ctx, job, 10)
	require.NoError(t, err)
	assert.Empty(t, queued, "the files are started once")
}

// A job for a file reads all of it, so the file is left out no longer, and a
// file with a job that waits is not recorded as left out.
func TestLeftOutFiles_AJobForTheFileReplacesTheRecord(t *testing.T) {
	h := newScanHarness(t, 1)
	ctx := t.Context()
	store := h.leftOut(t)
	_, err := store.LeaveOut(ctx, h.fileJob("conn"), []string{"en.json"})
	require.NoError(t, err)

	h.request(t, "push-1")
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusQueued: 1}, h.statuses(t))
	n, err := store.LeaveOut(ctx, h.fileJob("conn"), []string{"en.json"})
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusQueued: 1}, h.statuses(t))
}

// The job of a file and the record that nothing has read it change together, so
// the file never counts as both, also when the server stops between the two.
func TestLeftOutFiles_AJobAndTheRecordChangeTogether(t *testing.T) {
	h := newScanHarness(t, 1)
	ctx := t.Context()
	_, err := h.leftOut(t).LeaveOut(ctx, h.fileJob("conn"), []string{"en.json"})
	require.NoError(t, err)
	_, err = h.jobs.(*extractionJobStore).db.ExecContext(ctx, `
		CREATE FUNCTION fail_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'stopped'; END $$;
		CREATE TRIGGER fail_delete BEFORE DELETE ON extraction_jobs FOR EACH ROW EXECUTE FUNCTION fail_delete()`)
	require.NoError(t, err)

	job := h.fileJob("")
	job.ID, job.ItemName = id.New(), "en.json"
	require.ErrorContains(t, h.jobs.CreateExtractionJob(ctx, job), "stopped")
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusLeftOut: 1}, h.statuses(t))

	held, ok := h.jobs.(HeldExtractionStore)
	require.True(t, ok)
	_, err = held.HoldExtractionJob(ctx, job)
	require.ErrorContains(t, err, "stopped")
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusLeftOut: 1}, h.statuses(t))
}

// A file whose content is gone is neither counted nor started.
func TestLeftOutFiles_AFileWithoutContentIsNotCounted(t *testing.T) {
	h := newScanHarness(t, 1)
	store := h.leftOut(t)
	_, err := store.LeaveOut(t.Context(), h.fileJob("conn"), []string{"gone.md"})
	require.NoError(t, err)
	n, err := store.CountLeftOut(t.Context(), h.projectID, "conn")
	require.NoError(t, err)
	assert.Zero(t, n)
	queued, err := store.QueueLeftOut(t.Context(), h.fileJob("conn"), 10)
	require.NoError(t, err)
	assert.Empty(t, queued)
}

// A file that was moved has the same texts at a new path. Its names are copied
// from the file they were found in, with no model call, and a later change
// reads the changed text alone.
func TestExtractionWorker_AMovedFileIsNotReadAgain(t *testing.T) {
	h := newScanHarness(t, 12)
	read := func(name, push string) *ExtractionJob {
		job := h.fileJob("")
		job.ID, job.ItemName, job.PushID = id.New(), name, push
		require.NoError(t, h.jobs.CreateExtractionJob(t.Context(), job))
		require.NoError(t, h.queue.Enqueue(t.Context(), job.ID))
		h.run(t)
		done, err := h.jobs.GetExtractionJob(t.Context(), job.ID)
		require.NoError(t, err)
		require.Equal(t, ExtractionStatusCompleted, done.Status)
		return done
	}
	names := func(item string) map[string]int {
		out := map[string]int{}
		stored, err := h.content.GetBlocks(t.Context(), bstore.BlockQuery{ProjectID: h.projectID, Stream: "main", ItemName: item})
		require.NoError(t, err)
		for _, sb := range stored {
			if o := sb.Block.OverlayOf(model.OverlayEntity); o != nil {
				out[sb.Block.SourceText()] = len(o.Spans)
			}
		}
		return out
	}
	read("en.json", "push-1")
	require.Equal(t, 12, h.sent())
	found := names("en.json")
	require.NotZero(t, found["Acme widget number 3."])

	texts := make([]string, 0, 12)
	for text := range found {
		texts = append(texts, text)
	}
	h.store(t, "moved/en.json", texts...)
	job := read("moved/en.json", "push-2")
	assert.Equal(t, 12, h.sent(), "a moved file makes no model call")
	assert.Equal(t, 12, job.SkippedBlocks)
	assert.Equal(t, found, names("moved/en.json"), "it has the names of the file it was")

	texts[0] = "Acme widget, rewritten."
	h.store(t, "moved/en.json", texts...)
	read("moved/en.json", "push-3")
	assert.Equal(t, 13, h.sent(), "only the changed text is read")

	h.store(t, "new.json", append(texts[1:3:3], "Acme opens an office.")...)
	read("new.json", "push-4")
	assert.Equal(t, 16, h.sent(), "a file with a text of its own is read whole")
}
