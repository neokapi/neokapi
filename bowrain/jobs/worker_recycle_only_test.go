package jobs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sqlmemory "github.com/neokapi/neokapi/bowrain/memory"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	fwmemory "github.com/neokapi/neokapi/memory"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// countingDraftWork is a draft scope store that counts the attempts recorded.
type countingDraftWork struct{ recorded atomic.Int32 }

func (c *countingDraftWork) ReadDraftScope(context.Context, string, string, string, string) (bstore.DraftScope, error) {
	return bstore.DraftScope{}, nil
}

func (c *countingDraftWork) RecordDraftAttempt(context.Context, string, string, string, string, int64, bool) (string, error) {
	c.recorded.Add(1)
	return "", nil
}

func (c *countingDraftWork) RecordDraftedAgain(context.Context, string, string, string, []string) error {
	return nil
}

// A recycle-only job recycles what content memory holds and goes no further:
// its provider is never called, it counts no draft attempt, and the block
// memory does not cover stays untranslated. The same job without the flag
// calls the provider for that block.
func TestWorkerRecycleOnly_CallsNoProviderAndCountsNoAttempt(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	const wsSlug = "recycle-only"
	var calls atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(endpoint.Close)
	f.deps.ProviderStore = &fakeProviderResolver{cfg: bstore.ProviderConfig{
		ID: "cfg-ollama", Type: string(aiprovider.Ollama), BaseURL: endpoint.URL, Model: "llama3.2:3b",
	}}
	drafts := &countingDraftWork{}
	f.deps.DraftWork = drafts
	storekeytest.Workspace(t, f.db, "ws-1", wsSlug)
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
		ID:               "job-recycle-only",
		WorkspaceSlug:    wsSlug,
		WorkspaceID:      "ws-1",
		ProjectID:        f.projectID,
		ItemName:         "en.json",
		TargetLocale:     "fr",
		ProviderConfigID: "cfg-ollama",
		Status:           StatusQueued,
		RecycleOnly:      true,
	}
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	require.NoError(t, processJobWithDeps(ctx, f.deps, job.ID))

	got, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, got.Status, got.Error)
	assert.True(t, got.RecycleOnly, "the flag is stored")
	assert.Equal(t, 1, got.ViaMemory)
	assert.Zero(t, got.ViaAI)
	assert.Equal(t, 2, got.TotalBlocks, "the total is what the job owed before recycling")
	assert.Equal(t, 1, translatedBlocks(t, f, "fr"), "the block memory does not cover stays untranslated")
	assert.Zero(t, calls.Load(), "the provider is never called")
	assert.Zero(t, drafts.recorded.Load(), "recycling counts no draft attempt")

	drafting := &TranslationJob{
		ID:               "job-drafting",
		WorkspaceSlug:    wsSlug,
		WorkspaceID:      "ws-1",
		ProjectID:        f.projectID,
		ItemName:         "en.json",
		TargetLocale:     "fr",
		ProviderConfigID: "cfg-ollama",
		Status:           StatusQueued,
	}
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, drafting))
	_ = processJobWithDeps(ctx, f.deps, drafting.ID)
	assert.Positive(t, calls.Load(), "a drafting job calls the provider for what memory left")
}

// A request joins the queued draft job of its item and language, and the
// newest request's recycle_only wins, as its push and provider do: a run a
// budget gate refused makes the queued job recycle only, and a later run the
// gate lets through makes it draft again.
func TestQueueDraftJob_TheNewestRequestDecidesRecycleOnly(t *testing.T) {
	store, err := NewJobStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	request := func(push string, recycleOnly bool) *TranslationJob {
		job := &TranslationJob{
			ID: id.New(), WorkspaceSlug: "ws", ProjectID: "proj", ItemName: "a.json",
			TargetLocale: "fr", PushID: push, Status: StatusQueued, RecycleOnly: recycleOnly,
		}
		_, err := store.QueueDraftJob(ctx, job)
		require.NoError(t, err)
		return job
	}
	first := request("push-a", false)
	for _, step := range []struct {
		push        string
		recycleOnly bool
	}{{"push-b", true}, {"push-c", false}} {
		joined := request(step.push, step.recycleOnly)
		require.Equal(t, first.ID, joined.ID, "the request joins the queued job")
		got, err := store.GetJob(ctx, first.ID)
		require.NoError(t, err)
		assert.Equal(t, step.recycleOnly, got.RecycleOnly, step.push)
		assert.Equal(t, step.push, got.PushID)
	}
}
