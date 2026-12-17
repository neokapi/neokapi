package jobs

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// panicText is a panic value no user may read, and panicMarker the source text
// that makes panicProvider raise it.
const (
	panicText   = "secret-panic-value"
	panicMarker = "Detonate"
)

const panicProviderID aiprovider.ProviderID = "panic-demo"

var panicCalls atomic.Int32

func init() {
	aiprovider.RegisterProvider(
		aiprovider.ProviderInfo{Name: panicProviderID, Label: "Panicking demo (tests)", Keyless: true},
		func(cfg aiprovider.Config) aiprovider.LLMProvider {
			return panicProvider{DemoProvider: aiprovider.NewDemoProvider(cfg)}
		},
	)
}

// panicProvider answers as the demo provider does, and panics on a prompt that
// holds panicMarker. The translate tool calls it on goroutines of its own.
type panicProvider struct{ *aiprovider.DemoProvider }

func (panicProvider) Name() aiprovider.ProviderID { return panicProviderID }

func detonate(messages []aiprovider.Message) {
	for _, m := range messages {
		if strings.Contains(m.Text(), panicMarker) {
			panicCalls.Add(1)
			panic(panicText)
		}
	}
}

func (p panicProvider) Translate(ctx context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	detonate([]aiprovider.Message{aiprovider.TextMessage(aiprovider.RoleUser, req.Source)})
	return p.DemoProvider.Translate(ctx, req)
}

func (p panicProvider) Chat(ctx context.Context, messages []aiprovider.Message) (*aiprovider.ChatResponse, error) {
	detonate(messages)
	return p.DemoProvider.Chat(ctx, messages)
}

func (p panicProvider) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	detonate(messages)
	return p.DemoProvider.ChatStructured(ctx, messages, schema)
}

// runLoopUntil runs the translation worker until done answers true.
func runLoopUntil(t *testing.T, deps *WorkerDeps, done func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- RunWorkerWithDeps(ctx, deps) }()
	ok := assert.Eventually(t, done, 30*time.Second, 20*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-ended, context.Canceled)
	require.True(t, ok)
}

func statusOfJob(t *testing.T, js JobStore, id string) *TranslationJob {
	t.Helper()
	job, err := js.GetJob(t.Context(), id)
	require.NoError(t, err)
	return job
}

// A job whose work panics on every delivery is tried up to the attempt limit
// and then failed, in words a person can act on. The worker goes on: the job
// behind it in the queue runs.
func TestWorker_PanicFailsThatJobOnly(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	f.deps.Platform = &PlatformProviderConfig{Provider: string(panicProviderID)}
	f.deps.Concurrency = 1
	f.deps.MaxJobAttempts = 3
	bus := &recordingBus{}
	f.deps.EventBus = bus
	q := NewChannelQueue(8)
	f.deps.Queue = q
	require.NoError(t, f.billing.GrantCredits(ctx, "ws-panic", 5_000_000, billing.SourcePlan))
	require.NoError(t, f.deps.ContentStore.StoreBlocksForItem(ctx, f.projectID, "main", "bad.json",
		[]*model.Block{model.NewBlock("b1", panicMarker+" the first"), model.NewBlock("b2", "A second sentence.")}))
	f.seedChunkedItem(t, "good.json", 3)

	bad, good := f.chunkedJob("job-bad", "ws-panic", "bad.json"), f.chunkedJob("job-good", "ws-panic", "good.json")
	for _, job := range []*TranslationJob{bad, good} {
		require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
		require.NoError(t, q.Enqueue(ctx, job.ID))
	}
	panicCalls.Store(0)

	runLoopUntil(t, f.deps, func() bool {
		return statusOfJob(t, f.deps.JobStore, bad.ID).Status == StatusFailed &&
			statusOfJob(t, f.deps.JobStore, good.ID).Status == StatusCompleted
	})

	attempts, deferrals := f.budget(t, bad.ID)
	assert.Equal(t, 3, attempts, "each delivery spends an attempt")
	assert.Zero(t, deferrals)
	assert.EqualValues(t, 3, panicCalls.Load(), "the job runs once per attempt and no more")
	assert.Empty(t, q.ch, "no message is left to deliver the job again")

	failed := statusOfJob(t, f.deps.JobStore, bad.ID)
	assert.Contains(t, failed.Error, "internal error")
	assert.Contains(t, failed.Error, bad.ID)
	assert.NotContains(t, failed.Error, panicText)
	assert.NotContains(t, failed.Error, ".go:")

	var announced []platev.Event
	for _, ev := range bus.published() {
		if ev.Type == platev.EventFlowFailed {
			announced = append(announced, ev)
		}
	}
	require.Len(t, announced, 1, "the failure is announced once, after the last attempt")
	assert.NotContains(t, announced[0].Data["error"], panicText)

	var held int
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT count(*) FROM ai_quota_reservations`).Scan(&held))
	assert.Zero(t, held, "the quota the job set aside is given back")
}

// panicAfterWrites runs a push's writes and panics before they commit, for the
// first n pushes.
type panicAfterWrites struct {
	*bstore.PostgresStore
	left atomic.Int32
}

func (s *panicAfterWrites) ApplyPush(ctx context.Context, fn func(store.PushApplier) error) error {
	return s.PostgresStore.ApplyPush(ctx, func(tx store.PushApplier) error {
		if err := fn(tx); err != nil {
			return err
		}
		if s.left.Add(-1) >= 0 {
			panic(panicText)
		}
		return nil
	})
}

func pushedBlocks(t *testing.T, cs store.ContentStore, projectID string) []*venue.StoredBlock {
	t.Helper()
	got, err := cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: projectID, Stream: "main", ItemName: "en.json", Limit: 100})
	require.NoError(t, err)
	return got
}

// A panic inside a push's transaction leaves nothing the push wrote. The next
// delivery applies the push whole, and one that panics every time fails.
func TestWorker_PanicInsideATransactionWritesNothing(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	content := &panicAfterWrites{PostgresStore: deps.ContentStore.(*bstore.PostgresStore)}
	deps.ContentStore = content
	deps.MaxJobAttempts = 2
	q := NewChannelQueue(8)
	deps.Queue = q
	const projectID = "panic-project"
	require.NoError(t, content.CreateProject(ctx, &store.Project{ID: projectID, Name: "Panic"}))
	blocks := []*pb.SyncBlock{{Id: "b1", ItemName: "en.json", SourceText: "Hello", Translatable: true}}

	content.left.Store(2)
	lost := uploadPush(t, deps, "job-panic-1", projectID, blocks, nil)
	require.NoError(t, q.Enqueue(ctx, lost.ID))
	runLoopUntil(t, deps, func() bool { return statusOfJob(t, deps.JobStore, lost.ID).Status == StatusFailed })
	assert.Empty(t, pushedBlocks(t, content, projectID), "neither attempt left a block behind")
	assert.NotContains(t, statusOfJob(t, deps.JobStore, lost.ID).Error, panicText)

	content.left.Store(1)
	retried := uploadPush(t, deps, "job-panic-2", projectID, blocks, nil)
	require.NoError(t, q.Enqueue(ctx, retried.ID))
	runLoopUntil(t, deps, func() bool { return statusOfJob(t, deps.JobStore, retried.ID).Status == StatusCompleted })
	assert.Len(t, pushedBlocks(t, content, projectID), 1)
}

// A block write holds its transaction open between calls, with nothing to roll
// it back when the work between them panics but the end of the work's context.
func TestContainWork_EndsATransactionLeftOpen(t *testing.T) {
	f := newBillingWorkerFixture(t)
	cs := f.deps.ContentStore.(*bstore.PostgresStore)
	err := containWork(t.Context(), "test", func(ctx context.Context) error {
		_, err := cs.BeginBlockWrite(ctx, f.projectID, "main")
		require.NoError(t, err)
		panic(panicText)
	})
	require.True(t, panicked(err))
	assert.Eventually(t, func() bool { return f.db.Stats().InUse == 0 }, 10*time.Second, 10*time.Millisecond,
		"the transaction's connection is back in the pool")
}

// A forge fetch that panics is retried like one that fails, and the connector
// shows a message without the panic's value.
func TestForgeIngest_PanicIsAnOrdinaryFailure(t *testing.T) {
	rec := &lastErrorRecorder{}
	err := ForgeIngest(observe.WithRequestID(t.Context(), "job-7"), ForgeIngestDeps{Fetcher: nilFetcher{}, Recorder: rec}, ForgeIngestParams{})
	require.True(t, panicked(err))
	assert.True(t, isTransientError(err))
	assert.Contains(t, rec.last, "job-7")
	assert.NotContains(t, rec.last, "nil pointer")
}

type nilFetcher struct{ ConnectorFetcher }

type lastErrorRecorder struct {
	ConnectorSyncRecorder
	last string
}

func (r *lastErrorRecorder) SetLastError(_ context.Context, _, _, msg string) error {
	r.last = msg
	return nil
}

// A scan whose model call panics is tried to the limit and failed, and the
// scan behind it runs.
func TestContextScanWorker_PanicFailsThatScanOnly(t *testing.T) {
	f := newContextScanFixture(t)
	f.deps.Platform = &PlatformProviderConfig{Provider: string(panicProviderID)}
	f.deps.MaxJobAttempts = 2
	bad := f.seedJob(t, "ws-scan", ContextScanRequest{PasteText: panicMarker + " the corpus. " + demoPasteText, ProfileName: "Bad"})
	good := f.seedJob(t, "ws-scan", ContextScanRequest{PasteText: demoPasteText, ProfileName: "Good"})
	for _, id := range []string{bad.ID, good.ID} {
		require.NoError(t, f.deps.Queue.Enqueue(t.Context(), id))
	}

	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- RunContextScanWorker(ctx, f.deps) }()
	get := func(id string) *ContextScanJob {
		job, err := f.deps.Store.GetContextScanJob(t.Context(), id)
		require.NoError(t, err)
		return job
	}
	assert.Eventually(t, func() bool {
		return get(bad.ID).Status == ContextScanStatusFailed && get(good.ID).Status == ContextScanStatusCompleted
	}, 30*time.Second, 20*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-ended, context.Canceled)
	assert.Contains(t, get(bad.ID).Error, "internal error")
	assert.NotContains(t, get(bad.ID).Error, panicText)
	assert.False(t, f.logs.contains(panicText), "the scan's log does not carry the panic's value")
}

// panickingReviewQueue panics on every item an extraction files.
type panickingReviewQueue struct{}

func (panickingReviewQueue) CreateReviewItem(context.Context, *ReviewQueueItem) error {
	panic(panicText)
}

// An extraction that panics goes back to the queue while it has attempts left,
// and is failed after the last one.
func TestExtractionWorker_PanicStopsAtTheLimit(t *testing.T) {
	db := newTestWorkerDeps(t)
	cs := db.ContentStore.(*bstore.PostgresStore)
	ctx := t.Context()
	const projectID = "extract-panic"
	require.NoError(t, cs.CreateProject(ctx, &store.Project{ID: projectID, Name: "Extract", DefaultSourceLanguage: "en"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "en.json",
		[]*model.Block{model.NewBlock("b1", "Acme widget number 1.")}))
	es := newTestExtractionStore(t)
	job := &ExtractionJob{ID: id.New(), WorkspaceSlug: "ws", ProjectID: projectID, ItemName: "en.json", Status: ExtractionStatusQueued}
	require.NoError(t, es.CreateExtractionJob(ctx, job))
	srv, _ := newExtractionModel(t)
	q := NewChannelQueue(8)
	require.NoError(t, q.Enqueue(ctx, job.ID))
	deps := &ExtractionWorkerDeps{
		ExtractionJobStore: es, ContentStore: cs, Queue: q, MaxJobAttempts: 2,
		ReviewQueueCreator: panickingReviewQueue{},
		Platform:           &PlatformProviderConfig{Provider: "openai", APIKey: "k", Model: "test-model", BaseURL: srv.URL},
	}

	runCtx, cancel := context.WithCancel(ctx)
	ended := make(chan error, 1)
	go func() { ended <- RunExtractionWorker(runCtx, deps) }()
	var got *ExtractionJob
	assert.Eventually(t, func() bool {
		var err error
		got, err = es.GetExtractionJob(ctx, job.ID)
		return err == nil && got.Status == ExtractionStatusFailed
	}, 30*time.Second, 20*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-ended, context.Canceled)
	require.NotNil(t, got)
	assert.Contains(t, got.Error, "internal error")
	assert.NotContains(t, got.Error, panicText)
	assert.Empty(t, q.ch)
}

// panicOnceSweep panics on its first sweep and reports each later one.
type panicOnceSweep struct {
	StaleSweepStore
	once  sync.Once
	swept chan struct{}
}

func (s *panicOnceSweep) SweepStaleProcessing(context.Context, time.Duration, int) ([]string, int, error) {
	s.once.Do(func() { panic(panicText) })
	select {
	case s.swept <- struct{}{}:
	default:
	}
	return nil, 0, nil
}

// A sweep that panics is the loss of that sweep: the sweeper sweeps again.
func TestStaleJobSweeper_SweepsAgainAfterAPanic(t *testing.T) {
	st := &panicOnceSweep{swept: make(chan struct{}, 1)}
	s := NewStaleJobSweeper(st, NewChannelQueue(1), time.Minute, 5*time.Millisecond, 1)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- s.Run(ctx) }()
	select {
	case <-st.swept:
	case <-time.After(10 * time.Second):
		t.Error("the sweeper did not sweep after the panic")
	}
	cancel()
	require.ErrorIs(t, <-ended, context.Canceled)
}

// The text of a panicked job fits the summary a notification carries.
func TestJobPanicError_FitsTheSummary(t *testing.T) {
	msg := (&jobPanicError{ref: id.New()}).Error()
	assert.Equal(t, msg, failureSummary(msg))
}
