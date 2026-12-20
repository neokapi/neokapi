package jobs

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/core/model"
)

// creditJob is a job on f's item, on the platform's account or on a saved
// config of the workspace.
func creditJob(f *billingWorkerFixture, id, wsID, providerConfigID string) *TranslationJob {
	return &TranslationJob{
		ID: id, WorkspaceSlug: "acme-" + wsID, WorkspaceID: wsID, ProjectID: f.projectID,
		ItemName: "en.json", TargetLocale: "fr", ProviderConfigID: providerConfigID,
		Model: "demo", Status: StatusQueued,
	}
}

// runThroughWorker creates the job and runs it through the worker's entry
// point, returning the job as stored after and what the worker returned.
func runThroughWorker(t *testing.T, f *billingWorkerFixture, job *TranslationJob) (*TranslationJob, error) {
	t.Helper()
	require.NoError(t, f.deps.JobStore.CreateJob(t.Context(), job))
	err := processJobWithDeps(t.Context(), f.deps, job.ID)
	after, gerr := f.deps.JobStore.GetJob(t.Context(), job.ID)
	require.NoError(t, gerr)
	return after, err
}

// frenchDrafted counts the item's blocks that hold a French target.
func frenchDrafted(t *testing.T, f *billingWorkerFixture) int {
	t.Helper()
	blocks, err := f.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: "en.json"})
	require.NoError(t, err)
	n := 0
	for _, sb := range blocks {
		if sb.Block.TargetText("fr") != "" {
			n++
		}
	}
	return n
}

// A platform job on a workspace whose credits were spent after it was queued
// drafts nothing. It stops with the needs_credits class, which holds the
// run's work rather than reporting a failure.
func TestWorkerCredits_ZeroCreditsDraftNothing(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	// Granted, then spent by other work after the job was queued.
	require.NoError(t, f.billing.GrantCredits(ctx, "ws-zero", 100, billing.SourcePlan))
	require.NoError(t, f.billing.DeductCredits(ctx, "ws-zero", 100, "ai_translation", "other-work"))
	job, err := runThroughWorker(t, f, creditJob(f, "job-zero", "ws-zero", "platform"))
	require.ErrorIs(t, err, resilience.ErrNeedsCredits)
	assert.Equal(t, StatusFailed, job.Status)
	assert.Equal(t, string(resilience.FailureNeedsCredits), job.ErrorClass)
	assert.Zero(t, frenchDrafted(t, f))
	assert.Equal(t, resilience.ReasonNeedsCredits, resilience.PublicReason(resilience.FailureClass(job.ErrorClass), job.Error))
}

// Credits that run out partway through a job keep the chunks already drafted
// and stop the rest.
func TestWorkerCredits_RunOutPartway(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	more := make([]*model.Block, 0, translationProgressChunk+10)
	for i := range translationProgressChunk + 10 {
		more = append(more, model.NewBlock(fmt.Sprintf("c%d", i), fmt.Sprintf("Sentence number %d", i)))
	}
	require.NoError(t, f.deps.ContentStore.StoreBlocksForItem(ctx, f.projectID, "main", "en.json", more))
	// One credit: the first chunk is drafted and spends more than that.
	require.NoError(t, f.billing.GrantCredits(ctx, "ws-partway", 1, billing.SourcePlan))

	job, err := runThroughWorker(t, f, creditJob(f, "job-partway", "ws-partway", "platform"))
	require.ErrorIs(t, err, resilience.ErrNeedsCredits)
	assert.Equal(t, string(resilience.FailureNeedsCredits), job.ErrorClass)
	assert.Equal(t, translationProgressChunk, frenchDrafted(t, f), "the first chunk stays drafted, the rest waits")
	assert.Equal(t, translationProgressChunk, job.DoneBlocks)
}

// A job on the workspace's own key runs whatever its credits.
func TestWorkerCredits_OwnKeyIgnoresCredits(t *testing.T) {
	f := newBillingWorkerFixture(t)
	job, err := runThroughWorker(t, f, creditJob(f, "job-own", "ws-own", "cfg-1"))
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, job.Status)
	assert.Equal(t, 2, frenchDrafted(t, f))
}
