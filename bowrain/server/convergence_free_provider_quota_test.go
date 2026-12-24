package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// spendHarnessQuota caps the AI quota of a workspace at limit tokens and
// records that much usage, in PostgreSQL, so the quota is spent.
func spendHarnessQuota(t *testing.T, h *outageHarness, workspaceID string, limit int) {
	t.Helper()
	_, err := h.db.ExecContext(t.Context(),
		`INSERT INTO ai_quotas (workspace_slug, monthly_limit) VALUES ($1, $2)`, workspaceID, limit)
	require.NoError(t, err)
	require.NoError(t, h.quota.RecordUsage(t.Context(), jobs.AIUsageRecord{
		WorkspaceID: workspaceID, ProjectID: "elsewhere", Model: "gpt", Operation: "translate", TotalTokens: limit,
	}))
	h.s.QuotaStore = h.quota
}

// A workspace that has spent its AI quota parks the work a billed provider
// would draft. Once it drafts on a provider that costs nothing, the hold
// monitor's recheck releases that work and the run converges, without a
// token added to the quota.
func TestHold_QuotaHoldIsReleasedForAProviderThatCostsNothing(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	const limit = 1_000
	p := h.projectIn("free", "ws-free")
	spendHarnessQuota(t, h, "ws-free", limit)

	// On the platform provider, which is billed, the spent quota holds the
	// work.
	r := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, r.State)
	assert.Equal(t, StallQuotaExceeded, r.StallReason)
	assert.ElementsMatch(t, []string{"a.json/fr", "b.json/fr"}, h.held(p, StallQuotaExceeded))
	assert.Zero(t, h.jobsOf(p))

	// The workspace saves a provider that costs nothing. Nothing tells the
	// server: the monitor's recheck finds the gate open for it.
	h.saved.Store(&bstore.ProviderConfig{ID: "cfg-free", Type: string(aiprovider.Demo)})
	h.s.convergence.outage.tick = 20 * time.Millisecond
	h.s.convergence.outage.budgetEvery = 0
	h.s.convergence.StartHoldMonitor()
	released := h.awaitRelease(p, r.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Empty(t, h.held(p, StallQuotaExceeded))

	usage, err := h.quota.GetUsageSummary(ctx, "ws-free")
	require.NoError(t, err)
	assert.EqualValues(t, limit, usage.UsedTokens, "the free provider's tokens are not counted")
}

// The gate asks the provider the project's jobs would run on: a billed one is
// refused while the quota is spent, and a free one is not.
func TestCreateTranslationJobs_QuotaGateSkipsAProviderThatCostsNothing(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.projectIn("gate", "ws-gate")
	spendHarnessQuota(t, h, "ws-gate", 1_000)
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)

	_, err = h.s.createTranslationJobs(ctx, proj, "main", []string{"a.json"}, []string{"fr"}, "push-1", "", "")
	require.ErrorIs(t, err, errStallQuotaExceeded, "the platform provider is billed")

	h.saved.Store(&bstore.ProviderConfig{ID: "cfg-metered", Type: string(aiprovider.OpenAI)})
	_, err = h.s.createTranslationJobs(ctx, proj, "main", []string{"a.json"}, []string{"fr"}, "push-2", "", "")
	require.ErrorIs(t, err, errStallQuotaExceeded, "a workspace's own billed key is still capped")

	h.saved.Store(&bstore.ProviderConfig{ID: "cfg-ollama", Type: string(aiprovider.Ollama), BaseURL: "https://ollama.example.com"})
	_, err = h.s.createTranslationJobs(ctx, proj, "main", []string{"a.json"}, []string{"fr"}, "push-ollama", "", "")
	require.ErrorIs(t, err, errStallQuotaExceeded, "Ollama takes any base URL, so it is capped like a billed provider")

	h.saved.Store(&bstore.ProviderConfig{ID: "cfg-pseudo", Type: string(aiprovider.PseudoAI)})
	ids, err := h.s.createTranslationJobs(ctx, proj, "main", []string{"a.json"}, []string{"fr"}, "push-3", "", "")
	require.NoError(t, err, "pseudo-ai costs nothing, so the spent quota does not refuse it")
	assert.Len(t, ids, 1)
}
