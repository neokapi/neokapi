package jobs

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/meteredai"
)

const (
	draftingWorkspace = "ws-own"
	draftingCredits   = 1_000_000
)

// newDraftingFixture is a worker whose workspace has credits, with a platform
// AI that counts its calls and answers none.
func newDraftingFixture(t *testing.T) (*billingWorkerFixture, *atomic.Int32) {
	t.Helper()
	f := newBillingWorkerFixture(t)
	storekeytest.Workspace(t, f.db, draftingWorkspace, "own")
	require.NoError(t, f.billing.GrantCredits(t.Context(), draftingWorkspace, draftingCredits, billing.SourcePlan))
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, "the platform must not be called", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	f.deps.Platform = &PlatformProviderConfig{Provider: "openai", APIKey: "k", Model: "platform-model", BaseURL: srv.URL}
	return f, &calls
}

// draftWith creates a job on the provider config the id names, and runs it.
func (f *billingWorkerFixture) draftWith(t *testing.T, id, providerConfigID string) *TranslationJob {
	t.Helper()
	require.NoError(t, f.deps.JobStore.CreateJob(t.Context(), &TranslationJob{
		ID: id, WorkspaceSlug: "own", WorkspaceID: draftingWorkspace, ProjectID: f.projectID,
		ItemName: "en.json", TargetLocale: "fr", ProviderConfigID: providerConfigID, Model: "demo", Status: StatusQueued,
	}))
	return f.again(t, id)
}

// again runs a job that is in the queue, and returns the row it leaves.
func (f *billingWorkerFixture) again(t *testing.T, id string) *TranslationJob {
	t.Helper()
	_ = processJobWithDeps(t.Context(), f.deps, id)
	job, err := f.deps.JobStore.GetJob(t.Context(), id)
	require.NoError(t, err)
	return job
}

func (f *billingWorkerFixture) creditsLeft(t *testing.T) int64 {
	t.Helper()
	left, err := f.billing.CheckCredits(t.Context(), draftingWorkspace)
	require.NoError(t, err)
	return left
}

// A job created while the server could not read the workspace's provider reads
// it before it drafts, and runs where the workspace's jobs run.
func TestWorker_ReadsTheWorkspaceProviderBeforeItDrafts(t *testing.T) {
	saved := fakeWorkspaceProviders{saved: map[string]bstore.ProviderConfig{
		draftingWorkspace: {ID: "cfg-own", Type: string(meteredai.Provider), Model: "own-model", APIKey: "sk-own"},
	}}

	t.Run("on the saved provider, for no credits", func(t *testing.T) {
		f, platformCalls := newDraftingFixture(t)
		f.deps.ProviderStore = saved
		job := f.draftWith(t, "job-own", WorkspaceProviderConfig)
		require.Equal(t, StatusCompleted, job.Status, "error: %s", job.Error)
		assert.Equal(t, 2, translatedBlocks(t, f, "fr"))
		assert.EqualValues(t, draftingCredits, f.creditsLeft(t))
		assert.Zero(t, platformCalls.Load())
	})

	t.Run("on the platform when the workspace saved none, for credits", func(t *testing.T) {
		f, _ := newDraftingFixture(t)
		f.deps.ProviderStore = fakeWorkspaceProviders{}
		f.deps.Platform = &PlatformProviderConfig{Provider: string(meteredai.Provider)}
		job := f.draftWith(t, "job-none", WorkspaceProviderConfig)
		require.Equal(t, StatusCompleted, job.Status, "error: %s", job.Error)
		assert.Equal(t, 2, translatedBlocks(t, f, "fr"))
		assert.Less(t, f.creditsLeft(t), int64(draftingCredits))
	})

	t.Run("not at all when the workspace saved none and has no credits", func(t *testing.T) {
		f, platformCalls := newDraftingFixture(t)
		f.deps.ProviderStore = fakeWorkspaceProviders{}
		f.deps.BillingHooks = &billing.UsageHooks{Store: &balanceLedger{}}
		job := f.draftWith(t, "job-no-credits", WorkspaceProviderConfig)
		assert.Equal(t, StatusFailed, job.Status)
		assert.Equal(t, string(resilience.FailureNeedsCredits), job.ErrorClass)
		assert.Zero(t, platformCalls.Load())
	})
}

// A saved provider that cannot be read is read again, and the job stops with
// the reason after the last attempt. It never drafts on the platform.
func TestWorker_AWorkspaceProviderThatCannotBeRead(t *testing.T) {
	unread := errors.New("connection refused")
	config := bstore.ProviderConfig{ID: "cfg-own", Type: string(meteredai.Provider), APIKey: "sk-own"}
	saved := map[string]bstore.ProviderConfig{draftingWorkspace: config}
	for name, tc := range map[string]struct {
		providerConfigID string
		store            fakeWorkspaceProviders
	}{
		"which one it is":                {WorkspaceProviderConfig, fakeWorkspaceProviders{latestErr: unread}},
		"its key, for a job that has it": {config.ID, fakeWorkspaceProviders{saved: saved, resolveErr: unread}},
	} {
		t.Run(name, func(t *testing.T) {
			f, platformCalls := newDraftingFixture(t)
			f.deps.MaxJobAttempts = 2
			f.deps.ProviderStore = tc.store
			job := f.draftWith(t, "job-unread", tc.providerConfigID)
			assert.Equal(t, StatusQueued, job.Status, "the job is tried again: %s", job.Error)
			job = f.again(t, job.ID)
			assert.Equal(t, StatusFailed, job.Status)
			reason := resilience.PublicReason(resilience.FailureClass(job.ErrorClass), job.Error)
			assert.Contains(t, reason, "the AI provider configured for this workspace could not be read")
			assert.NotContains(t, reason, unread.Error())
			assert.Zero(t, translatedBlocks(t, f, "fr"))

			f.deps.ProviderStore = fakeWorkspaceProviders{saved: saved}
			job = f.draftWith(t, "job-read", tc.providerConfigID)
			assert.Equal(t, StatusCompleted, job.Status, "error: %s", job.Error)
			assert.Equal(t, 2, translatedBlocks(t, f, "fr"))
			assert.EqualValues(t, draftingCredits, f.creditsLeft(t))
			assert.Zero(t, platformCalls.Load(), "the platform's provider is not called")
		})
	}
}

// A job that only recycles from content memory calls no provider, so it does
// not wait for one.
func TestWorker_RecyclingNeedsNoProvider(t *testing.T) {
	f, _ := newDraftingFixture(t)
	f.deps.ProviderStore = fakeWorkspaceProviders{latestErr: errors.New("connection refused")}
	require.NoError(t, f.deps.JobStore.CreateJob(t.Context(), &TranslationJob{
		ID: "job-recycle", WorkspaceSlug: "own", WorkspaceID: draftingWorkspace, ProjectID: f.projectID,
		ItemName: "en.json", TargetLocale: "fr", ProviderConfigID: WorkspaceProviderConfig, Status: StatusQueued, RecycleOnly: true,
	}))
	job := f.again(t, "job-recycle")
	assert.Equal(t, StatusCompleted, job.Status, "error: %s", job.Error)
}

// The attempts to read a provider are spread out, as the attempts to read what
// applies to the content are.
func TestRetryDelay_AProviderThatCannotBeRead(t *testing.T) {
	err := &transientError{err: &ProviderUnreadError{Err: errors.New("connection refused")}}
	assert.Equal(t, contextReadRetryDelay, retryDelay(err))
}
