package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests drive the hold and the release end to end: the real run loop,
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
	// asks is what each call asks to translate: the call without the blocks it
	// shows beside those.
	asks []string
	// before, when set, runs at the start of every call with the call's
	// text, outside the lock, so a test can act while a job is translating.
	before func(text string)
	// blanking, when set, empties the translation of every text that
	// contains it.
	blanking string
	// rewriting, when set, is what becomes of every reply.
	rewriting func(reply string) string
}

var (
	theOutageFake     = &outageFake{}
	registerFakeOnce  sync.Once
	spendLimitRefusal = `{"error":{"message":"You exceeded your current quota, please check your plan and billing details: https://platform.openai.com/account/billing","type":"insufficient_quota"}}`
)

func (f *outageFake) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refusing, f.echo, f.calls, f.asks, f.before, f.blanking, f.rewriting = "", false, nil, nil, nil, "", nil
}

// drop makes every reply leave out word, as a model that keeps losing a
// term would.
func (f *outageFake) drop(word string) {
	f.rewrite(func(reply string) string { return strings.ReplaceAll(reply, word, "") })
}

// rewrite passes every reply through fn, or none for nil.
func (f *outageFake) rewrite(fn func(reply string) string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rewriting = fn
}

// rewritten returns reply as the fake gives it.
func (f *outageFake) rewritten(reply string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rewriting == nil {
		return reply
	}
	return f.rewriting(reply)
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

// call records one call and what it asks to translate, and reports the refusal it
// meets, if any.
func (f *outageFake) call(text, asks string) error {
	f.mu.Lock()
	before := f.before
	f.mu.Unlock()
	if before != nil {
		before(text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls, f.asks = append(f.calls, text), append(f.asks, asks)
	if f.refusing != "" && (f.refusing == "*" || strings.Contains(text, f.refusing)) {
		if f.echo {
			return fmt.Errorf("parse the model's reply to %q: You exceeded your current quota; rate limit reached", text)
		}
		return &aiprovider.APIError{Provider: "openai", Status: 429, Body: spendLimitRefusal}
	}
	return nil
}

// callsWith counts the recorded calls whose text contains s, also as a block beside
// those to translate.
func (f *outageFake) callsWith(s string) int { return countWith(f.snapshot(), s) }

// draftsOf counts the recorded calls that ask for a translation of a block that
// contains s.
func (f *outageFake) draftsOf(s string) int { return countWith(f.asked(), s) }

func countWith(calls []string, s string) int {
	n := 0
	for _, c := range calls {
		if strings.Contains(c, s) {
			n++
		}
	}
	return n
}

// asked returns what each recorded call asks to translate, in order.
func (f *outageFake) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asks)
}

// asksOf is the messages of a request for several blocks without the blocks it shows
// beside them.
func asksOf(messages []aiprovider.Message) string {
	var payload struct {
		Segments []struct {
			Text  string `json:"text"`
			Key   string `json:"key"`
			Prior any    `json:"prior"`
		} `json:"segments"`
	}
	if len(messages) == 0 || json.Unmarshal([]byte(messages[len(messages)-1].Text()), &payload) != nil || len(payload.Segments) == 0 {
		return fmt.Sprintf("%v", messages)
	}
	return fmt.Sprintf("%v %v", messages[:len(messages)-1], payload.Segments)
}

// snapshot returns the recorded calls' texts, in order.
func (f *outageFake) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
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
	alone := req
	alone.BlockContext.Before, alone.BlockContext.After = nil, nil
	if err := p.fake.call(text, fmt.Sprintf("%v", alone)); err != nil {
		return nil, err
	}
	if p.fake.blanks(text) {
		return &aiprovider.TranslateResponse{Translation: ""}, nil
	}
	resp, err := p.LLMProvider.Translate(ctx, req)
	if resp != nil {
		resp.Translation = p.fake.rewritten(resp.Translation)
	}
	return resp, err
}

func (p *fakeLLM) Chat(ctx context.Context, messages []aiprovider.Message) (*aiprovider.ChatResponse, error) {
	if err := p.fake.call(fmt.Sprintf("%v", messages), asksOf(messages)); err != nil {
		return nil, err
	}
	return p.LLMProvider.Chat(ctx, messages)
}

func (p *fakeLLM) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	text := fmt.Sprintf("%v", messages)
	if err := p.fake.call(text, asksOf(messages)); err != nil {
		return nil, err
	}
	if p.fake.blanks(text) {
		// A batch reply that holds no translation: the tool drafts each block
		// on its own (Translate), where the blank reply is refused.
		return &aiprovider.ChatResponse{Content: `{"translations":[]}`}, nil
	}
	resp, err := p.LLMProvider.ChatStructured(ctx, messages, schema)
	if resp != nil {
		resp.Content = p.fake.rewritten(resp.Content)
	}
	return resp, err
}

// outageHarness is one platform: PostgreSQL stores, a translation worker, a
// bus that records flow.failed, and the server whose orchestrator holds and
// releases. second builds another server over the same database.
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
	alerted  atomic.Int32 // held runs the last alert reported
	// quota is the AI usage the worker records, in the harness's database.
	quota *jobs.QuotaStoreDB
	// voice is the voice store the server and the worker read; it holds no
	// profile until a test creates one.
	voice *voicepg.PostgresVoiceStore
	// claims is the event claim store every server of the harness shares, as
	// production's servers share one, so a push event delivered again to any
	// of them is acted on once.
	claims *bstore.EventClaimStore
	// saved is the provider config every workspace has saved for its own
	// key; nil, the default, is none, and work runs on the platform provider.
	saved atomic.Pointer[bstore.ProviderConfig]
	// workerBilling is the worker's billing. It has no store until a test
	// gives it one, and a worker without a store checks no credits.
	workerBilling *billing.UsageHooks
}

// savedProvider answers the server's lookup of a workspace's latest provider
// config from the harness's saved config.
func (h *outageHarness) savedProvider(context.Context, string) (bstore.ProviderConfig, error) {
	if c := h.saved.Load(); c != nil {
		return *c, nil
	}
	return bstore.ProviderConfig{}, bstore.ErrProviderConfigNotFound
}

// Latest answers the worker's lookup of the provider in use.
func (h *outageHarness) Latest(ctx context.Context, workspaceID string) (bstore.ProviderConfig, error) {
	return h.savedProvider(ctx, workspaceID)
}

// Resolve answers the worker's resolution of a saved provider config.
func (h *outageHarness) Resolve(ctx context.Context, workspaceID, _ string) (bstore.ProviderConfig, error) {
	return h.savedProvider(ctx, workspaceID)
}

func newOutageHarness(t *testing.T) *outageHarness {
	t.Helper()
	return newOutageHarnessWith(t, nil)
}

// newOutageHarnessWith builds the harness with worker deps changed by tweak
// before the worker starts.
func newOutageHarnessWith(t *testing.T, tweak func(*jobs.WorkerDeps)) *outageHarness {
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
	qs, err := jobs.NewQuotaStore(db)
	require.NoError(t, err)

	bus := event.NewChannelEventBus()
	t.Cleanup(bus.Close)
	vs, err := voicepg.NewPostgresVoiceStore(db)
	require.NoError(t, err)
	h := &outageHarness{
		t: t, cs: cs, jobs: js, db: db, quota: qs, voice: vs,
		runs:          bstore.NewConvergenceRunStore(db.DB),
		outage:        jobs.NewAIOutageStore(db),
		claims:        bstore.NewEventClaimStore(db.DB),
		workerBilling: &billing.UsageHooks{},
	}
	bus.Subscribe(platev.EventFlowFailed, func(platev.Event) { h.failures.Add(1) })

	queue := jobs.NewChannelQueue(256)
	t.Cleanup(func() { _ = queue.Close() })
	h.s = h.server(queue, bus)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	deps := &jobs.WorkerDeps{
		QueueName:     "translation",
		JobStore:      js,
		ContentStore:  cs,
		Queue:         queue,
		Platform:      &jobs.PlatformProviderConfig{Provider: string(outageFakeProvider)},
		QuotaStore:    qs,
		ProviderStore: h,
		Outage:        h.outage,
		EventBus:      bus,
		DraftWork:     h.runs,
		VoiceStore:    vs,
		BillingHooks:  h.workerBilling,
	}
	if tweak != nil {
		tweak(deps)
	}
	go func() {
		defer close(done)
		_ = jobs.RunWorkerWithDeps(ctx, deps)
	}()
	t.Cleanup(func() { cancel(); <-done })
	// The harness's server reconciles: it takes the streams with work and
	// drives their views. A test that drives a view by hand holds its
	// stream first (holdStream).
	h.s.convergence.StartReconciler()
	t.Cleanup(func() { h.s.convergence.Close(context.Background()) })
	return h
}

// holdStream takes the stream for a test that drives its view by hand on the
// harness's server, and release gives it back. The test holds the stream before
// it opens the view: the reconciler takes an open view of a free stream at any
// time, and both would then drive it.
func (h *outageHarness) holdStream(projectID, stream string) (release func()) {
	h.t.Helper()
	ctx := context.Background()
	o := h.s.convergence
	key := streamKey{projectID, runStream(stream)}
	o.setWorking(key, true) // first, since the reconciler's lease has the same owner
	now := time.Now()
	took, err := h.runs.TakeStream(ctx, key.projectID, key.stream, o.instanceID, now.Add(time.Hour), now)
	require.NoError(h.t, err)
	require.True(h.t, took, "the test holds the stream")
	return func() {
		h.t.Helper()
		require.NoError(h.t, h.runs.ReleaseStream(ctx, key.projectID, key.stream, o.instanceID))
		o.setWorking(key, false)
	}
}

// server builds a server over the harness's database: the first one, or a
// second instance racing it.
func (h *outageHarness) server(queue jobs.Queue, bus platev.EventBus) *Server {
	s := &Server{
		ContentStore: h.cs, JobStore: h.jobs, JobQueue: queue,
		ConvergenceRunStore: h.runs, AIOutage: h.outage, EventBus: bus, VoiceStore: h.voice,
		latestProviderConfig: h.savedProvider, EventClaims: h.claims,
	}
	s.convergence = newConvergenceOrchestrator(s)
	s.convergence.reconcileEvery = 25 * time.Millisecond
	s.convergence.outage.alertAfter = 0
	s.convergence.outage.probeBase = 0
	s.convergence.outage.releaseEvery = time.Hour // one slot per test
	s.convergence.outage.probe = func(context.Context) error { return theOutageFake.call("probe", "") }
	s.convergence.outage.alert = func(o jobs.AIOutage) {
		h.alerts.Add(1)
		h.alerted.Store(int32(o.Holds))
	}
	return s
}

// project creates a project translated into French, with two items whose
// blocks are told apart by the words Alpha and Bravo.
func (h *outageHarness) project(name string) string {
	return h.projectIn(name, "")
}

// projectIn creates the project in a workspace.
func (h *outageHarness) projectIn(name, workspaceID string) string {
	t := h.t
	ctx := t.Context()
	if workspaceID != "" {
		_, err := h.db.ExecContext(ctx, `INSERT INTO workspaces (id, name, slug) VALUES ($1, $1, $1) ON CONFLICT DO NOTHING`, workspaceID)
		require.NoError(t, err)
	}
	p := &platstore.Project{
		Name: name, WorkspaceID: workspaceID, DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages: []model.LocaleID{model.LocaleFrench},
	}
	require.NoError(t, h.cs.CreateProject(ctx, p))
	require.NoError(t, EnsureDefaultCollection(ctx, h.cs, p.ID))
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
	n, err := h.countFrenchTargets(h.t.Context(), projectID, word)
	require.NoError(h.t, err)
	return n
}

func (h *outageHarness) countFrenchTargets(ctx context.Context, projectID, word string) (int, error) {
	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, b := range blocks {
		if b.Block != nil && strings.Contains(b.Block.SourceText(), word) && b.Block.HasTarget(model.LocaleFrench) {
			n++
		}
	}
	return n, nil
}

// drafted returns a channel closed once n of the project's blocks holding
// word have a French target, read on each change set the worker announces.
func (h *outageHarness) drafted(projectID, word string, n int) <-chan struct{} {
	done := make(chan struct{})
	var once sync.Once
	sub := h.s.EventBus.Subscribe(platev.EventContentChanged, func(ev platev.Event) {
		if ev.ProjectID != projectID {
			return
		}
		if got, err := h.countFrenchTargets(context.Background(), projectID, word); err == nil && got >= n {
			once.Do(func() { close(done) })
		}
	})
	h.t.Cleanup(func() { h.s.EventBus.Unsubscribe(sub) })
	return done
}

// latestRun returns the project's newest run.
func (h *outageHarness) latestRun(projectID string) *bstore.ConvergenceRun {
	h.t.Helper()
	runs, err := h.runs.ListRuns(h.t.Context(), projectID, 1)
	require.NoError(h.t, err)
	require.NotEmpty(h.t, runs)
	return runs[0]
}

// runCount counts the project's runs.
func (h *outageHarness) runCount(projectID string) int {
	h.t.Helper()
	runs, err := h.runs.ListRuns(h.t.Context(), projectID, 100)
	require.NoError(h.t, err)
	return len(runs)
}

// held returns the project's main-stream rows held for reason, as
// "item/locale".
func (h *outageHarness) held(projectID string, reason convergence.StallReason) []string {
	h.t.Helper()
	work, err := h.runs.HeldWork(h.t.Context(), projectID, "main")
	require.NoError(h.t, err)
	var out []string
	for _, r := range work[reason] {
		out = append(out, r[0]+"/"+r[1])
	}
	return out
}

// awaitRelease waits for the run a release started on the project, the one
// after `after`, to end, and returns it.
func (h *outageHarness) awaitRelease(projectID, after string) *bstore.ConvergenceRun {
	h.t.Helper()
	return h.awaitNext(projectID, after, triggerHoldReleased)
}

// awaitNext waits for the project's run after `after`, opened with trigger,
// to end, and returns it.
func (h *outageHarness) awaitNext(projectID, after, trigger string) *bstore.ConvergenceRun {
	h.t.Helper()
	var next string
	require.Eventually(h.t, func() bool {
		r := h.latestRun(projectID)
		if r.ID == after {
			return false
		}
		next = r.ID
		return true
	}, 30*time.Second, 50*time.Millisecond, "no run started for project %s", projectID)
	r := h.await(next)
	assert.Equal(h.t, trigger, r.Trigger)
	return r
}

// A run that meets the platform's spend limit holds its work: no flow.failed
// for the workspace, nothing it had not started left failed, the items it was
// drafting held with ai_unavailable, and the operators alerted once however
// many jobs and runs met it. Recovery releases each stream's held work,
// newest first and one stream per slot, and the run the release starts
// finishes it without sending what was translated before the outage to the
// AI service again.
func TestAIOutage_HoldThenReleaseWithoutDoubleWork(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p1 := h.project("first")
	p2 := h.project("second")

	// The spend limit is reached between the two items: the Alpha item is
	// translated, the Bravo item is refused. The worker runs both items' jobs
	// at once, so the Bravo call waits for the Alpha drafts: a refusal that
	// came first would take the Alpha job back before it started. The two jobs
	// can also send one request with the blocks of both items. It is refused
	// without waiting, because the Alpha drafts are made only after it, and each
	// job then sends its own.
	alpha := h.drafted(p1, "Alpha", 3)
	theOutageFake.onCall(func(text string) {
		if strings.Contains(text, "Bravo") && !strings.Contains(text, "Alpha") {
			select {
			case <-alpha:
			case <-t.Context().Done():
			}
		}
	})
	theOutageFake.refuse("Bravo")
	r1 := h.await(h.start(h.s, p1).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, r1.State)
	assert.Equal(t, StallAIUnavailable, r1.StallReason)
	assert.Equal(t, resilience.ReasonAIUnavailable, r1.Error)
	assert.Equal(t, 3, h.frenchTargets(p1, "Alpha"), "work done before the outage is kept")
	assert.Zero(t, h.frenchTargets(p1, "Bravo"))
	assert.Equal(t, []string{"b.json/fr"}, h.held(p1, StallAIUnavailable),
		"the item the run did not finish is held, and the finished one is not")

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

	// A second project's run, started during the outage, holds its work
	// before it reaches the service, and queues no job.
	before := theOutageFake.total()
	r2 := h.await(h.start(h.s, p2).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, r2.State)
	assert.Equal(t, StallAIUnavailable, r2.StallReason)
	assert.Equal(t, before, theOutageFake.total(), "no call while the outage is open")
	assert.ElementsMatch(t, []string{"a.json/fr", "b.json/fr"}, h.held(p2, StallAIUnavailable))

	assert.Zero(t, h.failures.Load(), "nobody in the workspace is told about the outage")
	pushJobs, err := h.jobs.ListJobs(ctx, "", nil, 100)
	require.NoError(t, err)
	for _, j := range pushJobs {
		if j.ProjectID == p2 {
			assert.True(t, j.RecycleOnly, "the held run queued only jobs that recycle from content memory")
		}
		if j.Status == jobs.StatusFailed {
			assert.Equal(t, string(resilience.FailurePlatformAI), j.ErrorClass, "a job that met the outage carries its class")
			assert.Equal(t, "b.json", j.ItemName, "only the job that reached the service failed")
		}
	}

	// Ticks on two servers alert once, with both holds counted. The service
	// is still refusing, so neither releases anything.
	theOutageFake.refuse("*")
	second := h.server(jobs.NewChannelQueue(1), nil)
	for range 3 {
		h.s.convergence.outageTick(ctx)
		second.convergence.outageTick(ctx)
	}
	assert.Equal(t, int32(1), h.alerts.Load(), "one alert per outage")
	assert.Equal(t, int32(2), h.alerted.Load(), "the alert says how many runs the outage held")
	open, err = h.outage.Open(ctx)
	require.NoError(t, err)
	assert.True(t, open, "a refused probe keeps the outage open")
	assert.Equal(t, 1, h.runCount(p1), "nothing is released while the outage is open")
	assert.Equal(t, 1, h.runCount(p2))

	// The service is back. One tick probes, closes the outage and releases
	// one stream: the second project's, whose marks are newest. The pace
	// holds the first for the next slot.
	theOutageFake.refuse("")
	require.Positive(t, theOutageFake.callsWith("Alpha"), "the first project's Alpha blocks were sent before the outage")
	h.s.convergence.outageTick(ctx)
	open, err = h.outage.Open(ctx)
	require.NoError(t, err)
	assert.False(t, open)

	released := h.awaitRelease(p2, r2.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State, "the released work converges")
	assert.Equal(t, 3, h.frenchTargets(p2, "Alpha"))
	assert.Equal(t, 3, h.frenchTargets(p2, "Bravo"))
	assert.Empty(t, h.held(p2, StallAIUnavailable))
	assert.Equal(t, 1, h.runCount(p1), "one stream per slot: the first project waits")
	assert.NotEmpty(t, h.held(p1, StallAIUnavailable))

	// Both projects hold the same sentences, so the first project's Alpha
	// calls are counted from here.
	callsBeforeRelease := theOutageFake.callsWith("Alpha")
	require.NoError(t, h.outageSlotNow())
	h.s.convergence.outageTick(ctx)
	assert.Equal(t, bstore.ConvergenceRunConverged, h.awaitRelease(p1, r1.ID).State)
	assert.Equal(t, 3, h.frenchTargets(p1, "Bravo"))
	assert.Empty(t, h.held(p1, StallAIUnavailable))
	assert.Equal(t, callsBeforeRelease, theOutageFake.callsWith("Alpha"),
		"blocks translated before the outage are not sent to the AI service again")
	assert.Equal(t, int32(1), h.alerts.Load())
	assert.Zero(t, h.failures.Load())

	// Nothing is held any more, so a later slot starts nothing.
	require.NoError(t, h.outageSlotNow())
	h.s.convergence.outageTick(ctx)
	assert.Equal(t, 2, h.runCount(p1))
	assert.Equal(t, 2, h.runCount(p2))
}

// One workspace's refusal, which the probe does not confirm, holds its own
// work and nobody else's: a run that starts meanwhile goes ahead, the outage
// never opens, no operator is alerted, and the held work is released.
func TestAIOutage_UnconfirmedRefusalHoldsNoOneElse(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p1 := h.project("refused")
	p2 := h.project("bystander")

	theOutageFake.refuse("Bravo")
	r1 := h.await(h.start(h.s, p1).ID)
	require.Equal(t, StallAIUnavailable, r1.StallReason)

	// The service answers everyone else. A run that starts while the
	// refusal is unconfirmed is not held.
	theOutageFake.refuse("")
	r2 := h.await(h.start(h.s, p2).ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, r2.State, "another workspace's run goes ahead")
	assert.Empty(t, h.held(p2, StallAIUnavailable))

	// The probe is answered: the suspicion clears, nothing opens, and the
	// held work is released.
	h.s.convergence.outageTick(ctx)
	open, err := h.outage.Open(ctx)
	require.NoError(t, err)
	assert.False(t, open, "an unconfirmed refusal opens no outage")
	assert.Equal(t, bstore.ConvergenceRunConverged, h.awaitRelease(p1, r1.ID).State, "the held work is released")
	h.s.convergence.outageTick(ctx)
	assert.Zero(t, h.alerts.Load(), "no operator is alerted for one request")
}

// A failure whose text reads as a quota or a rate limit, because it carries
// the tenant's own content, is never taken for the account's: no work is held
// and no outage opens, even while the service would refuse a probe.
func TestAIOutage_TenantTextOpensNothing(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("wordy")

	theOutageFake.refuseEchoing("Bravo")
	r := h.await(h.start(h.s, p).ID)
	assert.NotEqual(t, StallAIUnavailable, r.StallReason, "the tenant's words hold nothing")
	assert.Empty(t, h.held(p, StallAIUnavailable))

	all, err := h.jobs.ListJobs(ctx, "", nil, 100)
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

// outageSlotNow makes the next release slot due, as the passing of the pace
// interval does.
func (h *outageHarness) outageSlotNow() error {
	_, err := h.db.ExecContext(context.Background(), `UPDATE ai_outage SET next_resume_at = NOW()`)
	return err
}

// A push during the outage starts a run that asks the gate again and holds
// the same work again: the stream has one set of held rows, and recovery
// releases it with one run. A mark on a held row returns it to needs_work.
func TestAIOutage_APushDuringTheOutageHoldsAgain(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("pushed")

	theOutageFake.refuse("*")
	first := h.await(h.start(h.s, p).ID)
	require.Equal(t, StallAIUnavailable, first.StallReason)
	require.Len(t, h.held(p, StallAIUnavailable), 2)

	// A push marks one of the held items: it is needs_work again, and its run
	// holds it again.
	require.NoError(t, h.runs.MarkWork(ctx, p, "main", []bstore.WorkMark{{Item: "a.json", Kind: bstore.WorkDraft, Source: true}}))
	assert.Equal(t, []string{"b.json/fr"}, h.held(p, StallAIUnavailable), "a mark returns a held row to needs_work")
	// The mark opens the stream's next view.
	newer := h.awaitNext(p, first.ID, triggerReconcile)
	require.Equal(t, StallAIUnavailable, newer.StallReason)
	assert.Len(t, h.held(p, StallAIUnavailable), 2, "the newer run holds the stream's work again")
	streams, err := unreadStreams(ctx, h.runs, p)
	require.NoError(t, err)
	assert.Empty(t, streams, "held work opens no view")

	// The suspicion clears and the service answers.
	_, cleared, err := h.outage.ClaimConfirm(ctx, 0)
	require.NoError(t, err)
	require.True(t, cleared)
	theOutageFake.refuse("")
	h.s.convergence.outageTick(ctx)
	assert.Equal(t, bstore.ConvergenceRunConverged, h.awaitRelease(p, newer.ID).State)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Equal(t, 3, h.runCount(p), "one run for the released stream")

	work, err := h.runs.HeldWork(ctx, p, "main")
	require.NoError(t, err)
	assert.Empty(t, work)
}

// Two servers racing to release the same stream start one run, and of two
// servers asking for a release slot at once, one gets it.
func TestAIOutage_TwoServersReleaseOneStream(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("raced")

	theOutageFake.refuse("*")
	held := h.await(h.start(h.s, p).ID)
	require.Equal(t, StallAIUnavailable, held.StallReason)
	theOutageFake.refuse("")

	second := h.server(h.s.JobQueue, nil)
	var released atomic.Int32
	var wg sync.WaitGroup
	for _, s := range []*Server{h.s, second, h.s, second} {
		wg.Go(func() {
			if s.convergence.releaseStream(ctx, p, "main", StallAIUnavailable) {
				released.Add(1)
			}
		})
	}
	wg.Wait()
	assert.Equal(t, int32(1), released.Load(), "one server releases the stream")
	assert.Equal(t, bstore.ConvergenceRunConverged, h.awaitRelease(p, held.ID).State)
	assert.Equal(t, 2, h.runCount(p))

	// The pace is shared too: of two servers ticking at once, one holds the
	// slot.
	_, _, err := h.outage.ClaimConfirm(ctx, 0)
	require.NoError(t, err)
	_, err = h.outage.ClaimRelease(ctx, 0)
	require.NoError(t, err)
	var slots atomic.Int32
	for range 4 {
		wg.Go(func() {
			if ok, _ := h.outage.ClaimRelease(ctx, time.Hour); ok {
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
