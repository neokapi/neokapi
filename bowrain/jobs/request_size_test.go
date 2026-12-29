package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// requestSizes records the translate requests of a test and returns how many
// blocks each has, in ascending order.
func requestSizes(t *testing.T) func() []int {
	t.Helper()
	var mu sync.Mutex
	var sizes []int
	t.Cleanup(aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
		mu.Lock()
		defer mu.Unlock()
		n := 1
		var payload struct{ Segments []prompt.BatchSegment }
		if json.Unmarshal([]byte(ex.Messages[len(ex.Messages)-1].Text()), &payload) == nil && len(payload.Segments) > 0 {
			n = len(payload.Segments)
		}
		sizes = append(sizes, n)
	}))
	return func() []int {
		mu.Lock()
		defer mu.Unlock()
		slices.Sort(sizes)
		return sizes
	}
}

// files stores a file for each number, with that many blocks.
func (f priorFixture) files(t *testing.T, blocks ...int) (names []string) {
	t.Helper()
	for i, n := range blocks {
		name := fmt.Sprintf("file%d.json", i)
		var texts []*model.Block
		for k := range n {
			b := model.NewBlock(fmt.Sprintf("%s-%d", name, k), fmt.Sprintf("File %d text %d", i, k))
			b.SourceLocale = "en"
			texts = append(texts, b)
		}
		require.NoError(t, f.cs.StoreItem(t.Context(), f.projectID, "main", &store.Item{Name: name, Format: "json", ItemType: "file"}))
		require.NoError(t, f.cs.StoreBlocksForItem(t.Context(), f.projectID, "main", name, texts))
		names = append(names, name)
	}
	return names
}

func (f priorFixture) requireDrafted(t *testing.T, names []string) {
	t.Helper()
	for _, name := range names {
		stored, err := f.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: name})
		require.NoError(t, err)
		for _, sb := range stored {
			assert.NotEmpty(t, sb.Block.TargetText("fr"), "%s: %s", name, sb.Block.SourceText())
		}
	}
}

// A job hands its blocks to the tool in chunks. A chunk is two large requests,
// unless the job sets how many blocks a request has.
func TestWorker_BlocksOfARequest(t *testing.T) {
	const most = translationRequestBlocks
	for batchSize, want := range map[int][]int{0: {30, most, most}, 40: {20, 30, 40, 40}} {
		t.Run(strconv.Itoa(batchSize), func(t *testing.T) {
			f := newPriorFixture(t)
			sizes := requestSizes(t)
			names := f.files(t, translationProgressChunk+30)
			f.run(t, "job-large", func(job *TranslationJob) { job.ItemName, job.BatchSize = names[0], batchSize })
			f.requireDrafted(t, names)
			assert.Equal(t, want, sizes())
		})
	}
}

// withoutOne is the demo provider, except that its translation of one source is
// always empty. It counts the requests for a single block.
type withoutOne struct {
	aiprovider.LLMProvider
	source string
	single atomic.Int32
}

func (p *withoutOne) Translate(ctx context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	p.single.Add(1)
	if req.Source == p.source {
		return &aiprovider.TranslateResponse{Model: "m"}, nil
	}
	return p.LLMProvider.Translate(ctx, req)
}

func (p *withoutOne) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	resp, err := p.LLMProvider.ChatStructured(ctx, messages, schema)
	if err != nil {
		return nil, err
	}
	var sent struct{ Segments []prompt.BatchSegment }
	var reply struct {
		Translations []struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"translations"`
	}
	if err := errors.Join(json.Unmarshal([]byte(messages[len(messages)-1].Text()), &sent), json.Unmarshal([]byte(resp.Content), &reply)); err != nil {
		return nil, err
	}
	for i := range reply.Translations {
		if sent.Segments[i].Text == p.source {
			reply.Translations[i].Text = ""
		}
	}
	content, err := json.Marshal(reply)
	resp.Content = string(content)
	return resp, err
}

// A block whose translation is rejected gets a request of its own and one
// correction. The other blocks of its request keep their translations, and the
// job is completed without the block.
func TestWorker_ARejectedBlockOfALargeRequest(t *testing.T) {
	const id aiprovider.ProviderID = "without-one"
	bad := &withoutOne{source: "File 0 text 7"}
	aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: id, Label: "Without one (tests)", Keyless: true},
		func(aiprovider.Config) aiprovider.LLMProvider { return bad })
	bad.LLMProvider = aiprovider.NewDemoProvider(aiprovider.Config{})

	f := newPriorFixture(t)
	f.deps.Platform = &PlatformProviderConfig{Provider: string(id)}
	var logged []string
	f.deps.LogFunc = func(_, level, message string, _ map[string]string) {
		if level == "warn" {
			logged = append(logged, message)
		}
	}
	names := f.files(t, translationRequestBlocks)
	f.run(t, "job-rejected", func(job *TranslationJob) { job.ItemName, job.StepID = names[0], "step" })

	assert.EqualValues(t, 2, bad.single.Load(), "the block on its own, and once with the reason")
	stored, err := f.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: names[0]})
	require.NoError(t, err)
	require.Len(t, stored, translationRequestBlocks)
	for _, sb := range stored {
		assert.Equal(t, sb.Block.SourceText() != bad.source, sb.Block.TargetText("fr") != "", sb.Block.SourceText())
	}
	require.Len(t, logged, 1)
	assert.Contains(t, logged[0], "No usable translation for 1 blocks")
}

// demoWithPause is the demo provider with the pause and the counts of slowProvider.
type demoWithPause struct{ *slowProvider }

func (p demoWithPause) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	if _, err := p.Chat(ctx, messages); err != nil {
		return nil, err
	}
	return p.LLMProvider.ChatStructured(ctx, messages, schema)
}

// The requests that jobs send at the same time are two for each job, and never
// more than the limit of their provider key.
func TestWorker_RequestsAtTheSameTime(t *testing.T) {
	const id aiprovider.ProviderID = "slow-demo"
	var slow *slowProvider
	aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: id, Label: "Slow demo (tests)", Keyless: true},
		func(aiprovider.Config) aiprovider.LLMProvider { return demoWithPause{slow} })
	for name, c := range map[string]struct {
		limit int
		most  int32
	}{
		"without a lower limit": {limit: 100, most: 6},
		"with a lower limit":    {limit: 4, most: 4},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPriorFixture(t)
			f.deps.Platform = &PlatformProviderConfig{Provider: string(id)}
			_, err := NewQuotaStore(f.db) // creates the rate limit table
			require.NoError(t, err)
			previous := sharedRateLimiter.Load()
			UseAIRateLimiter(NewAIRateLimiter(f.db, RateLimits{RPM: 1e6, TPM: 1e9, Concurrency: c.limit}))
			t.Cleanup(func() { UseAIRateLimiter(previous) })

			slow = &slowProvider{LLMProvider: aiprovider.NewDemoProvider(aiprovider.Config{}), pause: 20 * time.Millisecond}
			names := f.files(t, 2*translationProgressChunk, 2*translationProgressChunk, 2*translationProgressChunk)
			errs := make([]error, len(names))
			var wg sync.WaitGroup
			for i, name := range names {
				job := f.job("job-" + name)
				job.ItemName = name
				require.NoError(t, f.deps.JobStore.CreateJob(t.Context(), job))
				_, epoch, err := f.deps.JobStore.ClaimJob(t.Context(), job.ID)
				require.NoError(t, err)
				wg.Go(func() { errs[i] = executeTranslationWithDeps(t.Context(), f.deps, job, epoch) })
			}
			wg.Wait()
			require.NoError(t, errors.Join(errs...))
			f.requireDrafted(t, names)
			assert.EqualValues(t, 12, slow.calls.Load())
			assert.LessOrEqual(t, slow.peak.Load(), c.most)
		})
	}
}
