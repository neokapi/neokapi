package jobs

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/core/model"
)

// trialPlans is a billing store whose workspaces are at the end of their trial. It
// ends after endsAfter checks, and a workspace has a plan again once subscribed is
// true.
type trialPlans struct {
	subscribed atomic.Bool
	checks     atomic.Int32
	endsAfter  int32
}

func (p *trialPlans) GetSubscription(context.Context, string) (*billing.Subscription, error) {
	ended := time.Now().Add(-time.Hour)
	return &billing.Subscription{Plan: billing.PlanNone, Status: "active", TrialEndsAt: &ended}, nil
}

func (p *trialPlans) WorkspacePlan(context.Context, string) (billing.Plan, error) {
	if p.checks.Add(1) <= p.endsAfter || p.subscribed.Load() {
		return billing.PlanTeam, nil
	}
	return billing.PlanNone, nil
}

func (p *trialPlans) gate() *billing.WriteGate {
	return &billing.WriteGate{PaymentOpen: func() bool { return true }, Store: p}
}

const trialEnded = "The trial of this workspace has ended."

// A job that waited in the queue while the trial ended drafts nothing, whoever pays
// for the AI. Nobody is told about each job.
func TestWorkerReadOnly_DraftsNothing(t *testing.T) {
	f := newBillingWorkerFixture(t)
	bus := &recordingBus{}
	f.deps.EventBus = bus
	f.deps.BillingHooks.Gate = (&trialPlans{}).gate()
	for i, config := range []string{"platform", "cfg-1"} {
		job, err := runThroughWorker(t, f, creditJob(f, fmt.Sprintf("job-%d", i), "ws-ended", config))
		require.ErrorIs(t, err, resilience.ErrReadOnly)
		assert.Equal(t, StatusFailed, job.Status)
		assert.Equal(t, string(resilience.FailureReadOnly), job.ErrorClass)
		assert.Equal(t, resilience.ReasonReadOnly, resilience.PublicReason(resilience.FailureClass(job.ErrorClass), job.Error))
		announceJobFailure(t.Context(), f.deps, job.ID, err)
	}
	assert.Zero(t, frenchDrafted(t, f))
	assert.Empty(t, bus.published())
}

// A trial that ends while a job runs keeps the chunks that are drafted.
func TestWorkerReadOnly_EndsPartway(t *testing.T) {
	f := newBillingWorkerFixture(t)
	more := make([]*model.Block, 0, translationProgressChunk+10)
	for i := range translationProgressChunk + 10 {
		more = append(more, model.NewBlock(fmt.Sprintf("c%d", i), fmt.Sprintf("Sentence number %d", i)))
	}
	require.NoError(t, f.deps.ContentStore.StoreBlocksForItem(t.Context(), f.projectID, "main", "en.json", more))
	f.deps.BillingHooks.Gate = (&trialPlans{endsAfter: 2}).gate() // the start and the first chunk

	job, err := runThroughWorker(t, f, creditJob(f, "job-partway", "ws-partway", "cfg-1"))
	require.ErrorIs(t, err, resilience.ErrReadOnly)
	assert.Equal(t, string(resilience.FailureReadOnly), job.ErrorClass)
	assert.Equal(t, translationProgressChunk, frenchDrafted(t, f))
}

// A repository is not read for a read-only workspace.
func TestForgeIngestJob_ReadOnly(t *testing.T) {
	fetcher := &fakeIngestFetcher{}
	deps, cfgs, bus := newIngestFixture(t, fetcher)
	seedIngestConnector(t, cfgs)
	deps.BillingHooks = &billing.UsageHooks{Gate: (&trialPlans{}).gate()}
	job := NewForgeIngestJob("ws1", "conn1", "proj1", "forge-webhook")
	require.NoError(t, deps.JobStore.CreateJob(t.Context(), job))
	require.NoError(t, processJobWithDeps(t.Context(), deps, job.ID))

	got, err := deps.JobStore.GetJob(t.Context(), job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, got.Status)
	assert.Contains(t, got.Error, trialEnded)
	assert.Zero(t, fetcher.callCount())
	assert.Empty(t, bus.published())
	cfg, err := cfgs.Get(t.Context(), "ws1", "conn1")
	require.NoError(t, err)
	assert.Empty(t, cfg.LastError, "the connection has no error")
}

// A file of a read-only workspace is held, and read once after its owner subscribes.
func TestExtractionWorker_ReadOnly(t *testing.T) {
	h := newScanHarness(t, 10)
	plans := &trialPlans{}
	hooks := &billing.UsageHooks{Gate: plans.gate()}
	h.deps.BillingHooks = hooks
	queued := h.request(t, "push-1")
	require.NoError(t, h.queue.Enqueue(t.Context(), queued.ID))
	h.run(t)
	assert.Zero(t, h.sent())
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusFailed: 1, ExtractionStatusHeld: 1}, h.statuses(t))

	releaser := NewHeldExtractionReleaser(h.jobs, h.quota, hooks, nil, h.queue, 0)
	n, err := releaser.ReleaseOnce(t.Context())
	require.NoError(t, err)
	assert.Zero(t, n, "the workspace is still read-only")
	assert.Equal(t, 1, h.statuses(t)[ExtractionStatusHeld])

	plans.subscribed.Store(true)
	n, err = releaser.ReleaseOnce(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	h.run(t)
	assert.Equal(t, 10, h.sent())
}

// A scan of a read-only workspace ends with the reason, and calls no AI service.
func TestContextScanWorker_ReadOnly(t *testing.T) {
	f := newContextScanFixture(t)
	quota := &fakeQuotaStore{remaining: 1000}
	f.deps.QuotaStore = quota
	f.deps.BillingHooks = &billing.UsageHooks{Gate: (&trialPlans{}).gate()}
	job := f.seedJob(t, "ws-ended", ContextScanRequest{PasteText: demoPasteText})
	require.NoError(t, processContextScanJob(t.Context(), f.deps, job.ID))

	got, err := f.deps.Store.GetContextScanJob(t.Context(), job.ID)
	require.NoError(t, err)
	assert.Equal(t, ContextScanStatusFailed, got.Status)
	assert.Contains(t, got.Error, trialEnded)
	assert.Empty(t, quota.all())
}
