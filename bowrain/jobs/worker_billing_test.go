package jobs

import (
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/meteredai"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// billingWorkerFixture wires a translation worker against real Postgres content,
// job, quota and billing stores (testcontainers) plus an offline provider whose
// calls are metered (meteredai: the demo provider itself costs nothing).
type billingWorkerFixture struct {
	deps      *WorkerDeps
	billing   *billing.PgBillingStore
	quota     *QuotaStoreDB
	projectID string
	db        *storage.PgDB
}

func newBillingWorkerFixture(t *testing.T) *billingWorkerFixture {
	t.Helper()
	db := pgtest.NewTestDB(t)
	ctx := t.Context()

	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	js, err := NewJobStore(db)
	require.NoError(t, err)
	qs, err := NewQuotaStore(db)
	require.NoError(t, err)
	bs, err := billing.NewPgBillingStore(db)
	require.NoError(t, err)

	const projectID = "proj-1"
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID:                    projectID,
		Name:                  "Billing Test",
		DefaultSourceLanguage: "en",
		TargetLanguages:       []model.LocaleID{"fr"},
	}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{
		model.NewBlock("b1", "Hello world"),
		model.NewBlock("b2", "Goodbye now"),
	}))

	return &billingWorkerFixture{
		deps: &WorkerDeps{
			JobStore:      js,
			ContentStore:  cs,
			QuotaStore:    qs,
			BillingHooks:  &billing.UsageHooks{Store: bs}, // no Stripe/Notifier in tests
			Platform:      &PlatformProviderConfig{Provider: string(meteredai.Provider)},
			ProviderStore: &fakeProviderResolver{cfg: bstore.ProviderConfig{Type: string(meteredai.Provider)}},
		},
		billing:   bs,
		quota:     qs,
		projectID: projectID,
		db:        db,
	}
}

// budget reads a job's attempt and deferral counters, which the job model does
// not carry — they are bookkeeping, not state a caller acts on.
func (f *billingWorkerFixture) budget(t *testing.T, jobID string) (attempts, deferrals int) {
	t.Helper()
	require.NoError(t, f.db.QueryRowContext(t.Context(),
		`SELECT attempts, deferrals FROM translation_jobs WHERE id = $1`, jobID).
		Scan(&attempts, &deferrals))
	return attempts, deferrals
}

func (f *billingWorkerFixture) runJob(t *testing.T, job *TranslationJob) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	// Claim the job to obtain the lease epoch the per-chunk RenewLease gate
	// checks (Epic 003 double-run protection), mirroring the real worker loop.
	claimed, epoch, err := f.deps.JobStore.ClaimJob(ctx, job.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, executeTranslationWithDeps(ctx, f.deps, job, epoch))
}

// TestWorkerBilling_PlatformDeducts verifies that a platform-key job records AI
// usage (the abuse cap) AND deducts credits (Epic 004, tasks 1 + 4).
func TestWorkerBilling_PlatformDeducts(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	const (
		wsID   = "ws-platform"
		wsSlug = "acme"
	)
	storekeytest.Workspace(t, f.db, wsID, wsSlug)
	require.NoError(t, f.billing.GrantCredits(ctx, wsID, 1_000_000, billing.SourcePlan))

	f.runJob(t, &TranslationJob{
		ID:               "job-plat",
		WorkspaceSlug:    wsSlug,
		WorkspaceID:      wsID,
		ProjectID:        f.projectID,
		ItemName:         "en.json",
		TargetLocale:     "fr",
		ProviderConfigID: "platform",
		Model:            "demo",
		Status:           StatusQueued,
	})

	remaining, err := f.billing.CheckCredits(ctx, wsID)
	require.NoError(t, err)
	assert.Less(t, remaining, int64(1_000_000), "platform run must deduct credits")

	usage, err := f.quota.GetUsageSummary(ctx, wsID)
	require.NoError(t, err)
	assert.Positive(t, usage.UsedTokens, "platform run must record ai_usage (abuse cap)")
}

// The usage of a job is recorded under the model that did the work: the
// platform's own setting wins over the model the job requested.
func TestWorkerBilling_RecordsTheModelThatRan(t *testing.T) {
	tests := map[string]struct{ platform, requested, want string }{
		"the platform's model":       {"platform-model", "requested-model", "platform-model"},
		"the model the job requests": {"", "requested-model", "requested-model"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := newBillingWorkerFixture(t)
			storekeytest.Workspace(t, f.db, "ws-model", "acme")
			require.NoError(t, f.billing.GrantCredits(t.Context(), "ws-model", 1_000_000, billing.SourcePlan))
			f.deps.Platform.Model = tt.platform
			f.runJob(t, &TranslationJob{
				ID: "job-model", WorkspaceSlug: "acme", WorkspaceID: "ws-model", ProjectID: f.projectID,
				ItemName: "en.json", TargetLocale: "fr", ProviderConfigID: "platform", Model: tt.requested, Status: StatusQueued,
			})

			usage, err := f.quota.GetUsageByModel(t.Context(), "ws-model", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
			require.NoError(t, err)
			require.Len(t, usage, 1)
			assert.Equal(t, tt.want, usage[0].Model)
			assert.Positive(t, usage[0].TotalTokens)
		})
	}
}

// TestWorkerBilling_PlatformDeductsThroughReload is the BLOCKER-1 regression: it
// drives billing through the REAL worker entry point — processJobWithDeps, which
// claims the job and reloads it via GetJob before translating — not
// executeTranslationWithDeps directly. If workspace_id is not persisted on the
// translation_jobs row, job.WorkspaceID is "" after the reload, the platform
// deduction guard never fires, and no credits are burned. Exercising the reload
// path is what catches that (the direct-execute tests above mask it).
func TestWorkerBilling_PlatformDeductsThroughReload(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	const (
		wsID   = "ws-reload"
		wsSlug = "gamma"
	)
	storekeytest.Workspace(t, f.db, wsID, wsSlug)
	require.NoError(t, f.billing.GrantCredits(ctx, wsID, 1_000_000, billing.SourcePlan))

	job := &TranslationJob{
		ID:               "job-reload",
		WorkspaceSlug:    wsSlug,
		WorkspaceID:      wsID,
		ProjectID:        f.projectID,
		ItemName:         "en.json",
		TargetLocale:     "fr",
		ProviderConfigID: "platform",
		Model:            "demo",
		Status:           StatusQueued,
	}
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))

	// The billing workspace must survive the store round-trip — this is the
	// property the worker depends on to meter platform runs.
	reloaded, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, wsID, reloaded.WorkspaceID, "workspace_id must persist across the job store round-trip")

	// Drive the real worker path: claim → reload → translate → deduct.
	require.NoError(t, processJobWithDeps(ctx, f.deps, job.ID))

	remaining, err := f.billing.CheckCredits(ctx, wsID)
	require.NoError(t, err)
	assert.Less(t, remaining, int64(1_000_000), "platform run via the reload path must deduct credits")

	done, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, 1_000_000-remaining, billing.TokensToCredits(done.TokensUsed),
		"the finished job has the tokens it was billed for")
}

// TestWorkerBilling_BYORecordsButDoesNotDeduct verifies that a workspace
// bring-your-own-key job records AI usage but burns NO credits (Epic 004,
// task 4).
func TestWorkerBilling_BYORecordsButDoesNotDeduct(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	const (
		wsID   = "ws-byo"
		wsSlug = "beta"
	)
	storekeytest.Workspace(t, f.db, wsID, wsSlug)
	require.NoError(t, f.billing.GrantCredits(ctx, wsID, 1_000_000, billing.SourcePlan))

	f.runJob(t, &TranslationJob{
		ID:               "job-byo",
		WorkspaceSlug:    wsSlug,
		WorkspaceID:      wsID,
		ProjectID:        f.projectID,
		ItemName:         "en.json",
		TargetLocale:     "fr",
		ProviderConfigID: "cfg-1", // a saved per-workspace BYO config
		Model:            "demo",
		Status:           StatusQueued,
	})

	remaining, err := f.billing.CheckCredits(ctx, wsID)
	require.NoError(t, err)
	assert.Equal(t, int64(1_000_000), remaining, "BYO run must not burn credits")

	usage, err := f.quota.GetUsageSummary(ctx, wsID)
	require.NoError(t, err)
	assert.Positive(t, usage.UsedTokens, "BYO run must still record ai_usage (abuse cap)")
}
