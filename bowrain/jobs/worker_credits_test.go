package jobs

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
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

// slowDemo is the metered offline provider with the time a real one takes, so jobs
// that run at once overlap.
const slowDemo aiprovider.ProviderID = "slow-metered-demo"

func init() {
	aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: slowDemo, Label: "Slow demo (tests)", Keyless: true},
		func(cfg aiprovider.Config) aiprovider.LLMProvider {
			return slowDemoProvider{aiprovider.NewDemoProvider(cfg)}
		})
}

type slowDemoProvider struct{ *aiprovider.DemoProvider }

func (slowDemoProvider) Name() aiprovider.ProviderID { return slowDemo }

func (p slowDemoProvider) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	time.Sleep(50 * time.Millisecond)
	return p.DemoProvider.ChatStructured(ctx, messages, schema)
}

// Ten files that are translated at once use the credits that are there, and go past
// them by less than one chunk. What was drafted is kept.
func TestWorkerCredits_TenFilesAtOnce(t *testing.T) {
	const files = 10
	f := newBillingWorkerFixture(t)
	f.deps.Platform.Provider = string(slowDemo)
	ctx := t.Context()
	require.NoError(t, f.billing.GrantCredits(ctx, "ws-ten", 1, billing.SourcePurchased))
	jobs := make([]*TranslationJob, files)
	for n := range files {
		blocks := make([]*model.Block, 0, translationProgressChunk+10)
		for i := range translationProgressChunk + 10 {
			blocks = append(blocks, model.NewBlock(fmt.Sprintf("f%d-c%d", n, i), fmt.Sprintf("Sentence number %d of file %d", i, n)))
		}
		item := fmt.Sprintf("file-%d.json", n)
		require.NoError(t, f.deps.ContentStore.StoreBlocksForItem(ctx, f.projectID, "main", item, blocks))
		jobs[n] = creditJob(f, "job-"+item, "ws-ten", "platform")
		jobs[n].ItemName = item
		require.NoError(t, f.deps.JobStore.CreateJob(ctx, jobs[n]))
	}

	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Go(func() {
			assert.ErrorIs(t, processJobWithDeps(ctx, f.deps, job.ID), resilience.ErrNeedsCredits)
		})
	}
	wg.Wait()

	drafted := 0
	for _, job := range jobs {
		after, err := f.deps.JobStore.GetJob(ctx, job.ID)
		require.NoError(t, err)
		drafted += after.DoneBlocks
	}
	assert.Equal(t, translationProgressChunk, drafted, "one chunk uses up the credit")
	var charges int
	require.NoError(t, f.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM credit_ledger WHERE workspace_id = 'ws-ten' AND amount < 0`).Scan(&charges))
	assert.Equal(t, 1, charges)
	assertNothingReserved(t, f.db)
}

// reservedLedger records the credits that each reservation asks for.
type reservedLedger struct {
	*billing.PgBillingStore
	mu       sync.Mutex
	reserved []int64
}

func (l *reservedLedger) ReserveCredits(ctx context.Context, workspaceID, holder string, credits int64) (int64, billing.CreditOutcome, error) {
	l.mu.Lock()
	l.reserved = append(l.reserved, credits)
	l.mu.Unlock()
	return l.PgBillingStore.ReserveCredits(ctx, workspaceID, holder, credits)
}

// A chunk that uses more than its text suggests raises the reservation of the next one.
func TestWorkerCredits_ReservesWhatTheLastChunkUsed(t *testing.T) {
	const tokens = 20_000
	f := newBillingWorkerFixture(t)
	f.deps.Platform.Provider = string(longPromptDemo)
	ledger := &reservedLedger{PgBillingStore: f.billing}
	f.deps.BillingHooks = &billing.UsageHooks{Store: ledger}
	ctx := t.Context()
	require.NoError(t, f.billing.GrantCredits(ctx, "ws-long", 1_000_000, billing.SourcePurchased))
	blocks := make([]*model.Block, 0, translationProgressChunk+10)
	for i := range translationProgressChunk + 10 {
		blocks = append(blocks, model.NewBlock(fmt.Sprintf("c%d", i), fmt.Sprintf("Sentence number %d", i)))
	}
	require.NoError(t, f.deps.ContentStore.StoreBlocksForItem(ctx, f.projectID, "main", "en.json", blocks))
	_, err := runThroughWorker(t, f, creditJob(f, "job-long", "ws-long", "platform"))
	require.NoError(t, err)
	require.Len(t, ledger.reserved, 2)
	assert.Less(t, ledger.reserved[0], int64(tokens))
	assert.Greater(t, ledger.reserved[1], int64(tokens))
}

// longPromptDemo is the metered offline provider with long instructions.
const longPromptDemo aiprovider.ProviderID = "long-prompt-demo"

func init() {
	aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: longPromptDemo, Label: "Long prompt demo (tests)", Keyless: true},
		func(cfg aiprovider.Config) aiprovider.LLMProvider {
			return longPromptProvider{aiprovider.NewDemoProvider(cfg)}
		})
}

type longPromptProvider struct{ *aiprovider.DemoProvider }

func (longPromptProvider) Name() aiprovider.ProviderID { return longPromptDemo }

func (p longPromptProvider) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	resp, err := p.DemoProvider.ChatStructured(ctx, messages, schema)
	if err == nil {
		resp.Usage.InputTokens += 20_000
	}
	return resp, err
}

// A worker that stopped between the reservation and the charge leaves its
// reservation. The next run of the job takes its place.
func TestWorkerCredits_WorkerThatDied(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	storekeytest.Workspace(t, f.db, "ws-died", "acme-ws-died")
	require.NoError(t, f.billing.GrantCredits(ctx, "ws-died", 1000, billing.SourcePurchased))
	_, outcome, err := f.billing.ReserveCredits(ctx, "ws-died", "job-died", 1000)
	require.NoError(t, err)
	require.Equal(t, billing.CreditsReserved, outcome)

	job, err := runThroughWorker(t, f, creditJob(f, "job-died", "ws-died", "platform"))
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, job.Status)
	left, err := f.billing.CheckCredits(ctx, "ws-died")
	require.NoError(t, err)
	var used int64
	require.NoError(t, f.db.QueryRowContext(ctx,
		`SELECT SUM(total_tokens) FROM ai_usage WHERE workspace_slug = $1`, job.WorkspaceSlug).Scan(&used))
	assert.Positive(t, used)
	assert.Equal(t, 1000-billing.TokensToCredits(int(used)), left)
	assertNothingReserved(t, f.db)
}
