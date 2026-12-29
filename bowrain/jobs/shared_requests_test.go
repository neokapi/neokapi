package jobs

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// jobsFor returns a job for each file.
func (f priorFixture) jobsFor(names []string) (jobs []*TranslationJob) {
	for _, name := range names {
		job := f.job("job-" + f.projectID + "-" + name)
		job.ProjectID, job.ItemName = f.projectID, name
		jobs = append(jobs, job)
	}
	return jobs
}

// runAtOnce runs the jobs at the same time, as a worker does, and returns the
// error of each.
func runAtOnce(t *testing.T, deps *WorkerDeps, jobs []*TranslationJob) []error {
	t.Helper()
	deps.requests = tools.NewSharedRequests(sharedRequestWait)
	epochs, errs := make([]int64, len(jobs)), make([]error, len(jobs))
	for i, job := range jobs {
		require.NoError(t, deps.JobStore.CreateJob(t.Context(), job))
		claimed, epoch, err := deps.JobStore.ClaimJob(t.Context(), job.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		epochs[i] = epoch
	}
	var wg sync.WaitGroup
	for i, job := range jobs {
		wg.Go(func() { errs[i] = executeTranslationWithDeps(t.Context(), deps, job, epochs[i]) })
	}
	wg.Wait()
	return errs
}

func requireNoErrors(t *testing.T, errs []error) {
	t.Helper()
	for _, err := range errs {
		require.NoError(t, err)
	}
}

// The jobs of small files that run at the same time put their blocks in one
// request, and each job counts its share of the tokens.
func TestWorker_SmallFilesShareARequest(t *testing.T) {
	f := newPriorFixture(t)
	sizes := requestSizes(t)
	var tokens atomic.Int64
	t.Cleanup(aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) { tokens.Add(int64(ex.Usage.TotalTokens())) }))
	names := f.files(t, 3, 1, 4, 2)
	jobs := f.jobsFor(names)
	requireNoErrors(t, runAtOnce(t, f.deps, jobs))

	f.requireDrafted(t, names)
	assert.Equal(t, []int{10}, sizes())
	sum := 0
	for _, job := range jobs {
		assert.Positive(t, job.TokensUsed, job.ItemName)
		sum += job.TokensUsed
	}
	assert.EqualValues(t, tokens.Load(), sum, "the jobs count the tokens of the request once")
}

// A block that is rejected in a shared request gets requests of its own. The
// other blocks keep their translations, those of its file and of the others.
func TestWorker_ARejectedBlockOfASharedRequest(t *testing.T) {
	bad := &withoutOne{LLMProvider: aiprovider.NewDemoProvider(aiprovider.Config{}), source: "File 1 text 2"}
	aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: "without-one-shared", Label: "Without one (tests)", Keyless: true},
		func(aiprovider.Config) aiprovider.LLMProvider { return bad })
	f := newPriorFixture(t)
	f.deps.Platform = &PlatformProviderConfig{Provider: "without-one-shared"}
	sizes := requestSizes(t)
	names := f.files(t, 3, 4, 2)
	requireNoErrors(t, runAtOnce(t, f.deps, f.jobsFor(names)))

	assert.Equal(t, []int{9}, sizes())
	assert.EqualValues(t, 2, bad.single.Load(), "the block on its own, and once with the reason")
	for _, name := range names {
		stored, err := f.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: name})
		require.NoError(t, err)
		for _, sb := range stored {
			assert.Equal(t, sb.Block.SourceText() != bad.source, sb.Block.TargetText("fr") != "", sb.Block.SourceText())
		}
	}
}

// Jobs that set how many blocks a request has, and a re-draft, which a person
// waits for, send requests of their own.
func TestWorker_SharesNoRequest(t *testing.T) {
	t.Run("with a number of blocks", func(t *testing.T) {
		f := newPriorFixture(t)
		sizes := requestSizes(t)
		names := f.files(t, 3, 2)
		jobs := f.jobsFor(names)
		for _, job := range jobs {
			job.BatchSize = 2
		}
		requireNoErrors(t, runAtOnce(t, f.deps, jobs))
		f.requireDrafted(t, names)
		assert.Equal(t, []int{1, 2, 2}, sizes())
	})
	t.Run("two projects", func(t *testing.T) {
		f := newPriorFixture(t)
		sizes := requestSizes(t)
		names := f.files(t, 3, 2)
		other := f
		other.projectID = "proj-other"
		require.NoError(t, f.cs.CreateProject(t.Context(), &store.Project{
			ID: other.projectID, Name: "Other", WorkspaceID: priorWorkspace, DefaultSourceLanguage: "en",
			TargetLanguages: []model.LocaleID{"fr"}, Properties: map[string]string{"translate_after": "none"},
		}))
		otherNames := other.files(t, 4, 3)
		requireNoErrors(t, runAtOnce(t, f.deps, append(f.jobsFor(names), other.jobsFor(otherNames)...)))
		f.requireDrafted(t, names)
		other.requireDrafted(t, otherNames)
		assert.Equal(t, []int{5, 7}, sizes())
	})
	t.Run("a re-draft, or a provider that is not known yet", func(t *testing.T) {
		deps := &WorkerDeps{requests: tools.NewSharedRequests(sharedRequestWait)}
		job := TranslationJob{WorkspaceID: "w", ProjectID: "p", TargetLocale: "fr"}
		assert.NotNil(t, shareRequests(deps, &job))
		redraft := job
		redraft.RedraftBlock = "b"
		assert.Nil(t, shareRequests(deps, &redraft))
		unsettled := job
		unsettled.ProviderConfigID = WorkspaceProviderConfig
		assert.Nil(t, shareRequests(deps, &unsettled))
		assert.Nil(t, shareRequests(&WorkerDeps{}, &job), "a worker that shares no requests")
	})
}

// A job that the credit limit stops leaves the translations of the others.
func TestWorker_AJobWithoutCreditsLeavesTheOthers(t *testing.T) {
	f := newBillingWorkerFixture(t)
	const wsID = "ws-shared"
	storekeytest.Workspace(t, f.db, wsID, "shared")
	require.NoError(t, f.billing.GrantCredits(t.Context(), wsID, 1, billing.SourcePlan))
	var jobs []*TranslationJob
	for i := range 3 {
		item := fmt.Sprintf("small-%d.json", i)
		f.seedChunkedItem(t, item, 4)
		jobs = append(jobs, f.chunkedJob("job-"+item, wsID, item))
	}
	drafted := 0
	for i, err := range runAtOnce(t, f.deps, jobs) {
		stored, serr := f.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: jobs[i].ItemName})
		require.NoError(t, serr)
		if err != nil {
			require.ErrorIs(t, err, resilience.ErrNeedsCredits)
			continue
		}
		drafted++
		for _, sb := range stored {
			assert.NotEmpty(t, sb.Block.TargetText("fr"), "%s: %s", jobs[i].ItemName, sb.Block.SourceText())
		}
	}
	assert.Equal(t, 1, drafted, "the credits are enough for one job")
}
