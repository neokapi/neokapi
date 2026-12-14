package server

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests drive the pause and the resume end to end: the real run loop,
// the real translation worker, PostgreSQL for every store. Only the AI service
// is fake, so its calls can be counted and its outage switched on and off.

const outageFakeProvider aiprovider.ProviderID = "outage-fake"

// outageFake is the fake AI service: the demo provider behind a switch. While
// refusing is set, a call whose text contains it is refused the way OpenAI
// refuses an account over its spend limit. Every call is recorded.
type outageFake struct {
	mu       sync.Mutex
	refusing string
	// echo makes a refusal an untyped error that echoes the call's text with
	// words about quota and rate limits, the shape a tenant's own content
	// takes in an error a parse or the model's reply produced.
	echo  bool
	calls []string
	// before, when set, runs at the start of every call with the call's
	// text, outside the lock, so a test can act while a job is translating.
	before func(text string)
	// blanking, when set, empties the translation of every text that
	// contains it.
	blanking string
}

var (
	theOutageFake     = &outageFake{}
	registerFakeOnce  sync.Once
	spendLimitRefusal = `{"error":{"message":"You exceeded your current quota, please check your plan and billing details: https://platform.openai.com/account/billing","type":"insufficient_quota"}}`
)

func (f *outageFake) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refusing, f.echo, f.calls, f.before, f.blanking = "", false, nil, nil, ""
}

// blank makes every translation of a text that contains text come back
// empty, a reply the translate tool refuses as a draft.
func (f *outageFake) blank(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blanking = text
}

// blanks reports whether a translation of text comes back empty.
func (f *outageFake) blanks(text string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.blanking != "" && strings.Contains(text, f.blanking)
}

// onCall sets the function run at the start of every call.
func (f *outageFake) onCall(fn func(text string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.before = fn
}

// refuseEchoing refuses the calls whose text contains text with an untyped
// error carrying the tenant's words about quota and rate limits.
func (f *outageFake) refuseEchoing(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refusing, f.echo = text, true
}

func (f *outageFake) refuse(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refusing, f.echo = text, false
}

// call records one call and reports the refusal it meets, if any.
func (f *outageFake) call(text string) error {
	f.mu.Lock()
	before := f.before
	f.mu.Unlock()
	if before != nil {
		before(text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, text)
	if f.refusing != "" && (f.refusing == "*" || strings.Contains(text, f.refusing)) {
		if f.echo {
			return fmt.Errorf("parse the model's reply to %q: You exceeded your current quota; rate limit reached", text)
		}
		return &aiprovider.APIError{Provider: "openai", Status: 429, Body: spendLimitRefusal}
	}
	return nil
}

// callsWith counts the recorded calls whose text contains s.
func (f *outageFake) callsWith(s string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.Contains(c, s) {
			n++
		}
	}
	return n
}

func (f *outageFake) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// fakeLLM is the demo provider with every call passing through the fake.
type fakeLLM struct {
	aiprovider.LLMProvider
	fake *outageFake
}

func (p *fakeLLM) Name() aiprovider.ProviderID { return outageFakeProvider }

func (p *fakeLLM) Translate(ctx context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	text := fmt.Sprintf("%v", req)
	if err := p.fake.call(text); err != nil {
		return nil, err
	}
	if p.fake.blanks(text) {
		return &aiprovider.TranslateResponse{Translation: ""}, nil
	}
	return p.LLMProvider.Translate(ctx, req)
}

func (p *fakeLLM) Chat(ctx context.Context, messages []aiprovider.Message) (*aiprovider.ChatResponse, error) {
	if err := p.fake.call(fmt.Sprintf("%v", messages)); err != nil {
		return nil, err
	}
	return p.LLMProvider.Chat(ctx, messages)
}

func (p *fakeLLM) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	text := fmt.Sprintf("%v", messages)
	if err := p.fake.call(text); err != nil {
		return nil, err
	}
	if p.fake.blanks(text) {
		// A batch reply that holds no translation: the tool drafts each block
		// on its own (Translate), where the blank reply is refused.
		return &aiprovider.ChatResponse{Content: `{"translations":[]}`}, nil
	}
	return p.LLMProvider.ChatStructured(ctx, messages, schema)
}

// outageHarness is one platform: PostgreSQL stores, a translation worker, a
// bus that records flow.failed, and the server whose orchestrator pauses and
// resumes. second builds another server over the same database.
type outageHarness struct {
	t        *testing.T
	s        *Server
	cs       *bstore.PostgresStore
	runs     *bstore.ConvergenceRunStore
	jobs     jobs.JobStore
	outage   *jobs.AIOutageStore
	db       *storage.PgDB
	failures atomic.Int32
	alerts   atomic.Int32
	alerted  atomic.Int32 // paused runs the last alert reported
}

func newOutageHarness(t *testing.T) *outageHarness {
	t.Helper()
	registerFakeOnce.Do(func() {
		aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: outageFakeProvider, Label: "Outage fake", Local: true},
			func(cfg aiprovider.Config) aiprovider.LLMProvider {
				return &fakeLLM{LLMProvider: aiprovider.NewDemoProvider(cfg), fake: theOutageFake}
			})
	})
	theOutageFake.reset()

	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	js, err := jobs.NewJobStore(db)
	require.NoError(t, err)

	bus := event.NewChannelEventBus()
	t.Cleanup(bus.Close)
	h := &outageHarness{
		t: t, cs: cs, jobs: js, db: db,
		runs:   bstore.NewConvergenceRunStore(db.DB),
		outage: jobs.NewAIOutageStore(db),
	}
	bus.Subscribe(platev.EventFlowFailed, func(platev.Event) { h.failures.Add(1) })

	queue := jobs.NewChannelQueue(256)
	t.Cleanup(func() { _ = queue.Close() })
	h.s = h.server(queue, bus)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = jobs.RunWorkerWithDeps(ctx, &jobs.WorkerDeps{
			QueueName:    "translation",
			JobStore:     js,
			ContentStore: cs,
			Queue:        queue,
			Platform:     &jobs.PlatformProviderConfig{Provider: string(outageFakeProvider)},
			Outage:       h.outage,
			EventBus:     bus,
			DraftWork:    h.runs,
		})
	}()
	t.Cleanup(func() { cancel(); <-done })
	return h
}

// server builds a server over the harness's database: the first one, or a
// second instance racing it.
func (h *outageHarness) server(queue jobs.Queue, bus platev.EventBus) *Server {
	s := &Server{
		ContentStore: h.cs, JobStore: h.jobs, JobQueue: queue,
		ConvergenceRunStore: h.runs, AIOutage: h.outage, EventBus: bus,
	}
	s.convergence = newConvergenceOrchestrator(s)
	s.convergence.outage.alertAfter = 0
	s.convergence.outage.probeBase = 0
	s.convergence.outage.resumeEvery = time.Hour // one slot per test
	s.convergence.outage.probe = func(context.Context) error { return theOutageFake.call("probe") }
	s.convergence.outage.alert = func(o jobs.AIOutage) {
		h.alerts.Add(1)
		h.alerted.Store(int32(o.PausedRuns))
	}
	return s
}

// project creates a project translated into French, with two items whose
// blocks are told apart by the words Alpha and Bravo.
func (h *outageHarness) project(name string) string {
	t := h.t
	ctx := t.Context()
	p := &platstore.Project{
		Name: name, DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages: []model.LocaleID{model.LocaleFrench},
	}
	require.NoError(t, h.cs.CreateProject(ctx, p))
	require.NoError(t, EnsureDefaultCollection(ctx, h.cs, p.ID))
	require.NoError(t, EnsureMainStream(ctx, h.cs, p.ID))
	for _, item := range []struct{ name, word string }{{"a.json", "Alpha"}, {"b.json", "Bravo"}} {
		require.NoError(t, h.cs.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: item.name, Format: "json", ItemType: "file"}))
		blocks := make([]*model.Block, 0, 3)
		for i := range 3 {
			blocks = append(blocks, model.NewBlock(fmt.Sprintf("%s.%d", item.word, i), fmt.Sprintf("%s sentence number %d", item.word, i)))
		}
		require.NoError(t, h.cs.StoreBlocksForItem(ctx, p.ID, "main", item.name, blocks))
	}
	return p.ID
}

// start starts a run for the project, as a push does.
func (h *outageHarness) start(s *Server, projectID string) *bstore.ConvergenceRun {
	h.t.Helper()
	run, started, err := s.convergence.StartRun(context.Background(), projectID, "main", "push", nil)
	require.NoError(h.t, err)
	require.True(h.t, started)
	return run
}

// await waits for a run to leave the running state and returns it.
func (h *outageHarness) await(runID string) *bstore.ConvergenceRun {
	h.t.Helper()
	var got *bstore.ConvergenceRun
	require.Eventually(h.t, func() bool {
		r, err := h.runs.GetRun(context.Background(), runID)
		if err != nil || r.State == bstore.ConvergenceRunRunning {
			return false
		}
		got = r
		return true
	}, 60*time.Second, 50*time.Millisecond, "run %s never left running", runID)
	return got
}

// frenchTargets counts the project's blocks that hold a French target.
func (h *outageHarness) frenchTargets(projectID, word string) int {
	h.t.Helper()
	blocks, err := h.cs.GetBlocks(h.t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(h.t, err)
	n := 0
	for _, b := range blocks {
		if b.Block != nil && strings.Contains(b.Block.SourceText(), word) && b.Block.HasTarget(model.LocaleFrench) {
			n++
		}
	}
	return n
}

// A run that meets the platform's spend limit pauses: no flow.failed for the
// workspace, nothing it had not started left failed, and the operators alerted
// once however many jobs and runs met it. Recovery resumes the run on the
// project's current state, and what was translated before the pause is not
// sent to the AI service again.
func TestAIOutage_PauseThenResumeWithoutDoubleWork(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p1 := h.project("first")
	p2 := h.project("second")

	// The spend limit is reached between the two items: the Alpha item is
	// translated, the Bravo item is refused.
	theOutageFake.refuse("Bravo")
	r1 := h.await(h.start(h.s, p1).ID)
	assert.Equal(t, bstore.ConvergenceRunPaused, r1.State)
	assert.Equal(t, StallAIUnavailable, r1.StallReason)
	assert.Equal(t, resilience.ReasonAIUnavailable, r1.Error)
	assert.Equal(t, 3, h.frenchTargets(p1, "Alpha"), "work done before the outage is kept")
	assert.Zero(t, h.frenchTargets(p1, "Bravo"))

	open, err := h.outage.Open(ctx)
	require.NoError(t, err)
	assert.False(t, open, "one job's refusal opens nothing until a probe confirms it")

	// The probe is refused on the account too, which confirms the outage.
	theOutageFake.refuse("*")
	h.s.convergence.outageTick(ctx)
	open, err = h.outage.Open(ctx)
	require.NoError(t, err)
	assert.True(t, open, "a refused probe confirms the job's refusal and opens the outage")
	assert.Zero(t, h.alerts.Load(), "the alert waits for its tick")

	// A second project's run, started during the outage, pauses before it
	// reaches the service.
	before := theOutageFake.total()
	r2 := h.await(h.start(h.s, p2).ID)
	assert.Equal(t, bstore.ConvergenceRunPaused, r2.State)
	assert.Equal(t, before, theOutageFake.total(), "no call while the outage is open")

	assert.Zero(t, h.failures.Load(), "nobody in the workspace is told about the outage")
	pushJobs, err := h.jobs.ListJobs(ctx, "_anon", 100)
	require.NoError(t, err)
	for _, j := range pushJobs {
		if j.Status == jobs.StatusFailed {
			assert.Equal(t, string(resilience.FailurePlatformAI), j.ErrorClass, "a job that met the outage carries its class")
			assert.Equal(t, "b.json", j.ItemName, "only the job that reached the service failed")
		}
	}

	// Ticks on two servers alert once, with both paused runs counted. The
	// service is still refusing, so neither resumes anything.
	theOutageFake.refuse("*")
	second := h.server(jobs.NewChannelQueue(1), nil)
	for range 3 {
		h.s.convergence.outageTick(ctx)
		second.convergence.outageTick(ctx)
	}
	assert.Equal(t, int32(1), h.alerts.Load(), "one alert per outage")
	assert.Equal(t, int32(2), h.alerted.Load(), "the alert says how many runs the outage paused")
	open, err = h.outage.Open(ctx)
	require.NoError(t, err)
	assert.True(t, open, "a refused probe keeps the outage open")

	// The service is back. One tick probes, closes the outage and resumes
	// one run; the pace holds the other for the next slot.
	theOutageFake.refuse("")
	callsBeforeResume := theOutageFake.callsWith("Alpha")
	require.Positive(t, callsBeforeResume, "the Alpha blocks were sent once, before the pause")
	h.s.convergence.outageTick(ctx)
	open, err = h.outage.Open(ctx)
	require.NoError(t, err)
	assert.False(t, open)

	resumed := h.await(r1.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, resumed.State, "the run resumed and finished the pending work")
	assert.Equal(t, 3, h.frenchTargets(p1, "Bravo"))
	assert.Equal(t, callsBeforeResume, theOutageFake.callsWith("Alpha"),
		"blocks translated before the pause are not sent to the AI service again")

	still, err := h.runs.GetRun(ctx, r2.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunPaused, still.State, "one run per slot: the second waits")

	require.NoError(t, h.outageSlotNow())
	h.s.convergence.outageTick(ctx)
	assert.Equal(t, bstore.ConvergenceRunConverged, h.await(r2.ID).State)
	assert.Equal(t, 3, h.frenchTargets(p2, "Alpha"))
	assert.Equal(t, 3, h.frenchTargets(p2, "Bravo"))
	assert.Equal(t, int32(1), h.alerts.Load())
	assert.Zero(t, h.failures.Load())
}

// One workspace's refusal, which the probe does not confirm, pauses its own
// run and nobody else's: a run that starts meanwhile goes ahead, the outage
// never opens, no operator is alerted, and the paused run resumes.
func TestAIOutage_UnconfirmedRefusalPausesNoOneElse(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p1 := h.project("refused")
	p2 := h.project("bystander")

	theOutageFake.refuse("Bravo")
	r1 := h.await(h.start(h.s, p1).ID)
	require.Equal(t, bstore.ConvergenceRunPaused, r1.State)

	// The service answers everyone else. A run that starts while the
	// refusal is unconfirmed is not paused.
	theOutageFake.refuse("")
	r2 := h.await(h.start(h.s, p2).ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, r2.State, "another workspace's run goes ahead")

	// The probe is answered: the suspicion clears, nothing opens, and the
	// paused run resumes.
	h.s.convergence.outageTick(ctx)
	open, err := h.outage.Open(ctx)
	require.NoError(t, err)
	assert.False(t, open, "an unconfirmed refusal opens no outage")
	assert.Equal(t, bstore.ConvergenceRunConverged, h.await(r1.ID).State, "the paused run resumes")
	h.s.convergence.outageTick(ctx)
	assert.Zero(t, h.alerts.Load(), "no operator is alerted for one request")
}

// A failure whose text reads as a quota or a rate limit, because it carries
// the tenant's own content, is never taken for the account's: no run pauses
// and no outage opens, even while the service would refuse a probe.
func TestAIOutage_TenantTextOpensNothing(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("wordy")

	theOutageFake.refuseEchoing("Bravo")
	r := h.await(h.start(h.s, p).ID)
	assert.NotEqual(t, bstore.ConvergenceRunPaused, r.State, "the tenant's words do not pause the run")

	all, err := h.jobs.ListJobs(ctx, "_anon", 100)
	require.NoError(t, err)
	var failed int
	for _, j := range all {
		if j.Status == jobs.StatusFailed {
			failed++
			assert.Contains(t, j.Error, "quota", "the raw text is kept")
			assert.NotEqual(t, string(resilience.FailurePlatformAI), j.ErrorClass)
		}
	}
	require.Positive(t, failed)
	assert.Positive(t, h.failures.Load(), "the workspace is told about its own failure")

	// Even a probe the service would refuse finds nothing to confirm.
	theOutageFake.refuse("*")
	h.s.convergence.outageTick(ctx)
	open, err := h.outage.Open(ctx)
	require.NoError(t, err)
	assert.False(t, open, "text never opens the outage")
	assert.Zero(t, theOutageFake.callsWith("probe"), "nothing asked for a probe")
}

// outageSlotNow makes the next resume slot due, as the passing of the pace
// interval does.
func (h *outageHarness) outageSlotNow() error {
	_, err := h.db.ExecContext(context.Background(), `UPDATE ai_outage SET next_resume_at = NOW()`)
	return err
}

// A push during the outage starts a newer run, which pauses too. Recovery
// resumes one run for the project, the newest, and marks the older one
// superseded. A project whose newer run finished during the outage resumes
// nothing at all.
func TestAIOutage_NewerRunSupersedes(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("pushed")
	q := h.project("finished")

	theOutageFake.refuse("*")
	older := h.await(h.start(h.s, p).ID)
	require.Equal(t, bstore.ConvergenceRunPaused, older.State)
	newer := h.await(h.start(h.s, p).ID)
	require.Equal(t, bstore.ConvergenceRunPaused, newer.State)

	stale := h.await(h.start(h.s, q).ID)
	require.Equal(t, bstore.ConvergenceRunPaused, stale.State)
	// A run of the second project finished after the pause, as a run that
	// found nothing to send to the service would.
	finished := &bstore.ConvergenceRun{
		ProjectID: q, Stream: "main", Trigger: "push", State: bstore.ConvergenceRunConverged,
		CreatedAt: time.Now().UTC().Add(time.Second),
	}
	require.NoError(t, h.runs.CreateRun(ctx, finished))

	theOutageFake.refuse("")
	callsBefore := theOutageFake.total()
	h.s.convergence.outageTick(ctx)

	assert.Equal(t, bstore.ConvergenceRunConverged, h.await(newer.ID).State, "the newest paused run resumes")
	got, err := h.runs.GetRun(ctx, older.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunSuperseded, got.State, "the older paused run of the same project does not")
	got, err = h.runs.GetRun(ctx, stale.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunSuperseded, got.State, "a newer finished run supersedes the paused one")

	listed, err := h.runs.ListRuns(ctx, q, 10)
	require.NoError(t, err)
	for _, r := range listed {
		assert.NotEqual(t, bstore.ConvergenceRunRunning, r.State, "nothing starts for the project whose newer run finished")
	}
	// Only the resumed run reached the service: both projects hold the same
	// sentences, and only the first project's are translated.
	assert.Positive(t, theOutageFake.total()-callsBefore)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Zero(t, h.frenchTargets(q, "sentence"), "the superseded project's run translated nothing")
}

// Two servers racing to resume the same paused runs start one run.
func TestAIOutage_TwoServersResumeOneRun(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("raced")

	theOutageFake.refuse("*")
	paused := h.await(h.start(h.s, p).ID)
	require.Equal(t, bstore.ConvergenceRunPaused, paused.State)
	// The suspicion clears, as an answered probe clears it.
	_, cleared, err := h.outage.ClaimConfirm(ctx, 0)
	require.NoError(t, err)
	require.True(t, cleared)
	theOutageFake.refuse("")

	second := h.server(h.s.JobQueue, nil)
	list, err := h.runs.ListPausedRuns(ctx, 0)
	require.NoError(t, err)
	require.Len(t, list, 1)

	var started atomic.Int32
	var wg sync.WaitGroup
	for _, s := range []*Server{h.s, second, h.s, second} {
		wg.Go(func() {
			if s.convergence.resumeOne(ctx, list) != nil {
				started.Add(1)
			}
		})
	}
	wg.Wait()
	assert.Equal(t, int32(1), started.Load(), "one server resumes the run")
	assert.Equal(t, bstore.ConvergenceRunConverged, h.await(paused.ID).State)

	// The pace is shared too: of two servers ticking at once, one holds the
	// slot.
	_, err = h.outage.ClaimResume(ctx, 0)
	require.NoError(t, err)
	var slots atomic.Int32
	for range 4 {
		wg.Go(func() {
			if ok, _ := h.outage.ClaimResume(ctx, time.Hour); ok {
				slots.Add(1)
			}
		})
	}
	wg.Wait()
	assert.Equal(t, int32(1), slots.Load())
}

// A failure that is the work's own still fails the job and tells the
// workspace: the outage machinery leaves it alone.
func TestAIOutage_ItemFailureIsNotAnOutage(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()

	// A job whose project is gone fails on its own, before any AI call.
	job := &jobs.TranslationJob{
		ID: "job-own", WorkspaceSlug: "_anon", ProjectID: "no-such-project", ItemName: "a.json",
		TargetLocale: string(model.LocaleFrench), ProviderConfigID: "platform", Status: jobs.StatusQueued,
	}
	require.NoError(t, h.jobs.CreateJob(ctx, job))
	require.NoError(t, h.s.JobQueue.Enqueue(ctx, job.ID))
	require.Eventually(t, func() bool { return h.failures.Load() == 1 }, 30*time.Second, 50*time.Millisecond,
		"a job that fails on its own is announced")
	got, err := h.jobs.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, jobs.StatusFailed, got.Status)
	assert.Equal(t, string(resilience.FailureOwn), got.ErrorClass)
	open, err := h.outage.Open(ctx)
	require.NoError(t, err)
	assert.False(t, open, "an item's failure opens no outage")
}
