package jobs

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	sqlmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/meteredai"
	"github.com/neokapi/neokapi/core/model"
	fwmemory "github.com/neokapi/neokapi/memory"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// spendQuota caps the workspace at limit tokens and records that much usage,
// so its monthly AI quota is spent.
func spendQuota(t *testing.T, f *billingWorkerFixture, wsID, wsSlug string, limit int) {
	t.Helper()
	storekeytest.Workspace(t, f.db, wsID, wsSlug)
	_, err := f.db.ExecContext(t.Context(),
		`INSERT INTO ai_quotas (workspace_slug, monthly_limit) VALUES ($1, $2)`, wsSlug, limit)
	require.NoError(t, err)
	require.NoError(t, f.quota.RecordUsage(t.Context(), AIUsageRecord{
		WorkspaceID: wsID, ProjectID: f.projectID, Model: "gpt", Operation: "translate", TotalTokens: limit,
	}))
	remaining, err := f.quota.CheckQuota(t.Context(), wsID)
	require.NoError(t, err)
	require.LessOrEqual(t, remaining, int64(0))
}

// translatedBlocks counts the fixture item's blocks that carry a target in
// the locale.
func translatedBlocks(t *testing.T, f *billingWorkerFixture, locale model.LocaleID) int {
	t.Helper()
	blocks, err := f.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{
		ProjectID: f.projectID, Stream: "main", ItemName: "en.json",
	})
	require.NoError(t, err)
	n := 0
	for _, b := range blocks {
		if _, ok := b.Block.Edition(model.Variant(locale)); ok {
			n++
		}
	}
	return n
}

// A workspace that has spent its AI quota still drafts on a provider that
// costs nothing: the pseudo-ai job runs to completion through the worker's
// real entry point, and its tokens are neither counted against the quota nor
// deducted as credits.
func TestWorkerQuota_FreeProviderDraftsWhileTheQuotaIsSpent(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	const (
		wsID   = "ws-free"
		wsSlug = "free"
		limit  = 1_000
	)
	spendQuota(t, f, wsID, wsSlug, limit)
	require.NoError(t, f.billing.GrantCredits(ctx, wsID, 1_000_000, billing.SourcePlan))
	f.deps.ProviderStore = &fakeProviderResolver{cfg: bstore.ProviderConfig{
		ID: "cfg-pseudo", Type: string(aiprovider.PseudoAI), BaseURL: "latency=none",
	}}
	f.deps.PseudoAI = ParsePseudoAIAccess(wsID)

	job := &TranslationJob{
		ID:               "job-pseudo",
		WorkspaceSlug:    wsSlug,
		WorkspaceID:      wsID,
		ProjectID:        f.projectID,
		ItemName:         "en.json",
		TargetLocale:     "fr",
		ProviderConfigID: "cfg-pseudo",
		Status:           StatusQueued,
	}
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	require.NoError(t, processJobWithDeps(ctx, f.deps, job.ID))

	got, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, got.Status, "a pseudo-ai job is not refused by a spent quota: %s", got.Error)
	assert.Equal(t, 2, translatedBlocks(t, f, "fr"), "both blocks are drafted")

	usage, err := f.quota.GetUsageSummary(ctx, wsID)
	require.NoError(t, err)
	assert.EqualValues(t, limit, usage.UsedTokens, "pseudo-ai tokens are not counted against the quota")
	credits, err := f.billing.CheckCredits(ctx, wsID)
	require.NoError(t, err)
	assert.EqualValues(t, 1_000_000, credits, "pseudo-ai tokens burn no credits")
}

// Under the same spent quota, a job on a provider whose calls are billed is
// still refused, and nothing is drafted.
func TestWorkerQuota_MeteredProviderIsRefusedWhenTheQuotaIsSpent(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	const (
		wsID   = "ws-metered"
		wsSlug = "metered"
		limit  = 1_000
	)
	spendQuota(t, f, wsID, wsSlug, limit)
	f.deps.ProviderStore = &fakeProviderResolver{cfg: bstore.ProviderConfig{
		ID: "cfg-metered", Type: string(meteredai.Provider),
	}}

	job := &TranslationJob{
		ID:               "job-metered",
		WorkspaceSlug:    wsSlug,
		WorkspaceID:      wsID,
		ProjectID:        f.projectID,
		ItemName:         "en.json",
		TargetLocale:     "fr",
		ProviderConfigID: "cfg-metered",
		Status:           StatusQueued,
	}
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	require.ErrorIs(t, processJobWithDeps(ctx, f.deps, job.ID), resilience.ErrUsageLimit)

	got, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, got.Status)
	assert.Contains(t, got.Error, "quota exceeded")
	assert.Equal(t, string(resilience.FailureUsageLimit), got.ErrorClass, "the usage limit is the workspace's budget, not the work's failure")
	assert.False(t, got.ErrorQuota, "the server's own limit is no provider quota")
	assert.Equal(t, resilience.ReasonUsageLimit, resilience.PublicReason(resilience.FailureClass(got.ErrorClass), got.Error))
	assert.Zero(t, translatedBlocks(t, f, "fr"), "a refused job drafts nothing")
}

// Over a spent quota, a job on a billed provider still delivers what content
// memory holds: the block memory covers is translated and counted as
// recycled, and the job stops before its AI step with the usage limit, so the
// block memory does not cover stays owed.
func TestWorkerQuota_SpentQuotaStillRecyclesFromMemory(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	const (
		wsID   = "ws-recycle"
		wsSlug = "recycle"
		limit  = 1_000
	)
	spendQuota(t, f, wsID, wsSlug, limit)
	f.deps.ProviderStore = &fakeProviderResolver{cfg: bstore.ProviderConfig{
		ID: "cfg-metered", Type: string(meteredai.Provider),
	}}
	tm, err := sqlmemory.NewPostgresStoreFromDB(f.db, storekeytest.Key(t, wsSlug))
	require.NoError(t, err)
	require.NoError(t, tm.Add(ctx, fwmemory.Entry{
		ID: "e-hello",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Hello world"}}},
			"fr": {{Text: &model.TextRun{Text: "Bonjour le monde"}}},
		},
		HintSrcLang: "en",
	}))
	f.deps.MemoryResolver = MemoryResolverFunc(func(workspaceID string) (fwmemory.Store, error) {
		return sqlmemory.NewPostgresStoreFromDB(f.db, storekeytest.Of(t, f.db, workspaceID))
	})

	job := &TranslationJob{
		ID:               "job-recycle",
		WorkspaceSlug:    wsSlug,
		WorkspaceID:      wsID,
		ProjectID:        f.projectID,
		ItemName:         "en.json",
		TargetLocale:     "fr",
		ProviderConfigID: "cfg-metered",
		Status:           StatusQueued,
	}
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	require.ErrorIs(t, processJobWithDeps(ctx, f.deps, job.ID), resilience.ErrUsageLimit)

	got, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, got.Status)
	assert.Equal(t, string(resilience.FailureUsageLimit), got.ErrorClass)
	assert.Equal(t, 1, got.ViaMemory, "the block content memory covers is recycled")
	assert.Zero(t, got.ViaAI, "nothing is sent to the AI service")
	assert.Equal(t, 1, translatedBlocks(t, f, "fr"), "only the recycled block is translated")
}

// With quota to spare, the same split holds for what is counted: a metered
// provider's tokens are recorded and a free provider's are not.
func TestWorkerQuota_OnlyMeteredProvidersAreCounted(t *testing.T) {
	for _, tc := range []struct {
		provider aiprovider.ProviderID
		counted  bool
	}{
		{aiprovider.PseudoAI, false},
		{aiprovider.Demo, false},
		{meteredai.Provider, true},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			f := newBillingWorkerFixture(t)
			ctx := t.Context()
			const wsID, wsSlug = "ws-count", "count"
			storekeytest.Workspace(t, f.db, wsID, wsSlug)
			f.deps.ProviderStore = &fakeProviderResolver{cfg: bstore.ProviderConfig{
				ID: "cfg", Type: string(tc.provider), BaseURL: "latency=none",
			}}
			f.deps.PseudoAI = ParsePseudoAIAccess(wsID)

			job := &TranslationJob{
				ID: "job-count", WorkspaceSlug: wsSlug, WorkspaceID: wsID, ProjectID: f.projectID,
				ItemName: "en.json", TargetLocale: "fr", ProviderConfigID: "cfg", Status: StatusQueued,
			}
			require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
			require.NoError(t, processJobWithDeps(ctx, f.deps, job.ID))
			require.Equal(t, 2, translatedBlocks(t, f, "fr"))

			usage, err := f.quota.GetUsageSummary(ctx, wsID)
			require.NoError(t, err)
			if tc.counted {
				assert.Positive(t, usage.UsedTokens, "a metered provider's tokens are counted")
			} else {
				assert.Zero(t, usage.UsedTokens, "a free provider's tokens are not counted")
			}
		})
	}
}

// An Ollama config takes any base URL, so a workspace could point it at a
// remote endpoint and draft without bound on the platform's workers. It is
// metered like any provider that reaches a network: a spent quota refuses the
// job before the endpoint is called.
func TestWorkerQuota_OllamaIsRefusedWhenTheQuotaIsSpent(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	const (
		wsID   = "ws-ollama"
		wsSlug = "ollama"
		limit  = 1_000
	)
	spendQuota(t, f, wsID, wsSlug, limit)
	var calls atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(endpoint.Close)
	f.deps.ProviderStore = &fakeProviderResolver{cfg: bstore.ProviderConfig{
		ID: "cfg-ollama", Type: string(aiprovider.Ollama), BaseURL: endpoint.URL, Model: "llama3.2:3b",
	}}

	job := &TranslationJob{
		ID:               "job-ollama",
		WorkspaceSlug:    wsSlug,
		WorkspaceID:      wsID,
		ProjectID:        f.projectID,
		ItemName:         "en.json",
		TargetLocale:     "fr",
		ProviderConfigID: "cfg-ollama",
		Status:           StatusQueued,
	}
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	require.ErrorContains(t, processJobWithDeps(ctx, f.deps, job.ID), "quota exceeded")

	got, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, got.Status)
	assert.Contains(t, got.Error, "quota exceeded")
	assert.Zero(t, translatedBlocks(t, f, "fr"), "a refused job drafts nothing")
	assert.Zero(t, calls.Load(), "the endpoint is never called")
}
