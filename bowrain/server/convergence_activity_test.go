package server

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
)

// activityEvents keeps the convergence state events the bus delivers.
type activityEvents struct {
	mu     sync.Mutex
	events map[platev.EventType][]platev.Event
}

var activityEventTypes = []platev.EventType{
	platev.EventWorkDrafted, platev.EventWorkCheckFailed, platev.EventWorkHeld,
	platev.EventWorkNeedsPerson, platev.EventItemConverged, platev.EventLanguagePassedCheck,
	platev.EventLanguageFellBehind, platev.EventConvergenceActivitySummarized,
}

func collectActivity(t *testing.T, bus platev.EventBus) *activityEvents {
	t.Helper()
	c := &activityEvents{events: map[platev.EventType][]platev.Event{}}
	// One subscription to every type, so the events arrive in the order they
	// were published: each subscription has a goroutine of its own, and one
	// per type would let the summary, published last, arrive before the
	// events it follows.
	sub := bus.Subscribe("", func(ev platev.Event) {
		if !slices.Contains(activityEventTypes, ev.Type) {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.events[ev.Type] = append(c.events[ev.Type], ev)
	})
	t.Cleanup(func() { bus.Unsubscribe(sub) })
	return c
}

func (c *activityEvents) of(typ platev.EventType) []platev.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]platev.Event(nil), c.events[typ]...)
}

// awaitSummary waits for the n-th summary and returns it.
func (c *activityEvents) awaitSummary(t *testing.T, n int) platev.Event {
	t.Helper()
	var got platev.Event
	require.Eventually(t, func() bool {
		s := c.of(platev.EventConvergenceActivitySummarized)
		if len(s) < n {
			return false
		}
		got = s[n-1]
		return true
	}, 60*time.Second, 25*time.Millisecond, "the stream's activity was never summarized")
	return got
}

// activityRows counts the stream activity records not yet summarized.
func (h *outageHarness) activityRows(projectID string) int {
	h.t.Helper()
	var n int
	require.NoError(h.t, h.db.QueryRowContext(h.t.Context(),
		`SELECT COUNT(*) FROM convergence_activity WHERE project_id = $1`, projectID).Scan(&n))
	return n
}

// Two views of a stream in a row, the second opened by a mark made after the
// first ended, publish one event of each kind once the stream goes quiet: one
// work.drafted naming both views' items, one item.converged, one
// language.passed_check and one summary of two views.
func TestActivity_OneSummaryPerQuietPeriod(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	h.s.convergence.Close(ctx) // this test brings its own server
	s := h.server(h.s.JobQueue, h.s.EventBus)
	s.convergence.activityQuiet = 2 * time.Second
	s.convergence.StartReconciler()
	t.Cleanup(func() { s.convergence.Close(context.Background()) })
	got := collectActivity(t, h.s.EventBus)
	p := h.project("quiet")

	first := h.start(s, p)
	assert.Equal(t, bstore.ConvergenceRunConverged, h.await(first.ID).State)
	h.addItem(p, "c.json", "Charlie", 3)
	s.convergence.markWork(ctx, p, "main", bstore.WorkMark{Item: "c.json", Kind: bstore.WorkDraft, Source: true})
	second := h.awaitNext(p, first.ID, triggerReconcile)
	assert.Equal(t, bstore.ConvergenceRunConverged, second.State)

	sum := got.awaitSummary(t, 1)
	assert.Equal(t, "2", sum.Data["views"], "both views in one summary")
	assert.Equal(t, endedQuiet, sum.Data["ended"])
	assert.Equal(t, bstore.ConvergenceRunConverged, sum.Data["state"])
	assert.Equal(t, "fr", sum.Data["languages_passed"])
	assert.Empty(t, sum.Data["languages_behind"])
	assert.Equal(t, "true", sum.Data["deliver"], "an item of main converged and main is quiet")
	assert.Equal(t, "9", sum.Data["produced_count"])
	assert.JSONEq(t, `[{"locale":"fr","state":"shippable","produced":9}]`, sum.Data["standing"])

	drafted := got.of(platev.EventWorkDrafted)
	require.Len(t, drafted, 1, "one work.drafted per quiet period")
	assert.Equal(t, "a.json,b.json,c.json", drafted[0].Data["items"])
	assert.Equal(t, "fr", drafted[0].Data["locales"])
	assert.Len(t, got.of(platev.EventItemConverged), 1)
	passed := got.of(platev.EventLanguagePassedCheck)
	require.Len(t, passed, 1)
	assert.Equal(t, "fr", passed[0].Data["locales"])
	assert.Empty(t, got.of(platev.EventLanguageFellBehind))
	assert.Empty(t, got.of(platev.EventWorkHeld))
	assert.Zero(t, h.activityRows(p), "the summarized records are gone")
}

// The languages of a summary are the ones something was drafted in, each with its
// number, and not every language whose documents were read.
func TestActivity_NamesTheLanguagesSomethingWasProducedIn(t *testing.T) {
	sum := bstore.MergeActivity([]bstore.StreamActivity{
		{Views: 1, Drafted: map[string][]string{"de": {"a.json"}, "fr": {"a.json"}, "ja": {"a.json"}}, DraftedCount: 3, Produced: map[string]int{"fr": 2}},
		{Views: 1, Produced: map[string]int{"de": 1, "fr": 1}, State: bstore.ConvergenceRunParked},
	})
	assert.Equal(t, map[string]int{"de": 1, "fr": 3}, sum.Produced)
	assert.JSONEq(t, `[{"locale":"ja","state":"shippable"},{"locale":"de","state":"parked","produced":1},{"locale":"fr","state":"parked","produced":3}]`,
		languageStandingJSON([]string{"ja"}, []string{"de", "fr"}, sum))
	assert.JSONEq(t, `[{"locale":"de","state":"pending","produced":1},{"locale":"fr","state":"pending","produced":3}]`,
		languageStandingJSON(nil, nil, sum), "a busy stream has no state yet")

	h := newOutageHarness(t)
	got := collectActivity(t, h.s.EventBus)
	h.s.convergence.publishActivity(t.Context(), nil, h.project("two of three"), "main", endedCap, sum, time.Now())
	data := got.awaitSummary(t, 1).Data
	assert.Equal(t, "de,fr", data["locales"])
	assert.Equal(t, "2", data["locales_count"])
}

// A stream that stays busy is summarized when its oldest record reaches the
// cap. The cap's summary delivers nothing and compares no language: the
// delivery waits for the stream to go quiet, and the quiet summary carries
// it. A language that had passed and owes work again fell behind.
func TestActivity_TheCapSummarizesABusyStreamAndDeliveryWaitsForQuiet(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	h.s.convergence.Close(ctx) // summarized by hand below
	o := h.s.convergence
	got := collectActivity(t, h.s.EventBus)
	p := h.project("busy")
	require.NoError(t, h.runs.SetStreamLanguages(ctx, p, "main", map[string]string{"fr": bstore.LanguagePassed}))

	require.NoError(t, h.runs.RecordActivity(ctx, p, "main", bstore.StreamActivity{
		At: time.Now().Add(-2 * time.Hour), Views: 1, State: bstore.ConvergenceRunParked, StallReason: "needs_credits",
		Drafted: map[string][]string{"fr": {"a.json"}}, DraftedCount: 1,
		Held: map[string]int{"needs_credits": 1}, Converged: []string{"b.json"}, ConvergedCount: 1, Deliver: true,
	}))
	// Another server works the stream.
	took, err := h.runs.TakeStream(ctx, p, "main", "another-server", time.Now().Add(time.Hour), time.Now())
	require.NoError(t, err)
	require.True(t, took)
	o.summarizeActivity(ctx)

	sum := got.awaitSummary(t, 1)
	assert.Equal(t, endedCap, sum.Data["ended"])
	assert.Equal(t, "false", sum.Data["deliver"], "delivery waits for main to go quiet")
	assert.Empty(t, sum.Data["languages_passed"], "a busy stream's languages are not compared")
	held := got.of(platev.EventWorkHeld)
	require.Len(t, held, 1)
	assert.Equal(t, "needs_credits", held[0].Data["reasons"])
	assert.Equal(t, 1, h.activityRows(p), "the delivery owed is kept")

	// The stream goes quiet with French owing work.
	require.NoError(t, h.runs.ReleaseStream(ctx, p, "main", "another-server"))
	require.NoError(t, h.runs.HoldWork(ctx, p, "main", "fr", []string{"a.json"}, "needs_credits"))
	o.activityQuiet = 0
	o.summarizeActivity(ctx)

	quiet := got.awaitSummary(t, 2)
	assert.Equal(t, endedQuiet, quiet.Data["ended"])
	assert.Equal(t, "true", quiet.Data["deliver"])
	assert.Equal(t, "0", quiet.Data["views"])
	assert.Equal(t, "fr", quiet.Data["languages_behind"])
	behind := got.of(platev.EventLanguageFellBehind)
	require.Len(t, behind, 1)
	assert.Equal(t, "fr", behind[0].Data["locales"])
	assert.Len(t, got.of(platev.EventWorkDrafted), 1, "the quiet summary repeats nothing the cap published")
	assert.Zero(t, h.activityRows(p))
}

// Each summary announces the ship gates once: on item.converged, or on its
// first language event when no item converged.
func TestActivity_ShipGatesAnnounceOncePerSummary(t *testing.T) {
	ev := func(typ platev.EventType, data map[string]string) platev.Event {
		return platev.Event{Type: typ, ProjectID: "p", Data: data}
	}
	assert.True(t, announcesShipGates(ev(platev.EventItemConverged, nil)))
	converged := map[string]string{"converged_count": "2", "also_passed": "true"}
	assert.False(t, announcesShipGates(ev(platev.EventLanguagePassedCheck, converged)), "item.converged announced")
	assert.False(t, announcesShipGates(ev(platev.EventLanguageFellBehind, converged)))
	none := map[string]string{"converged_count": "0", "also_passed": "true"}
	assert.True(t, announcesShipGates(ev(platev.EventLanguagePassedCheck, none)))
	assert.False(t, announcesShipGates(ev(platev.EventLanguageFellBehind, none)), "language.passed_check announced")
	assert.True(t, announcesShipGates(ev(platev.EventLanguageFellBehind, map[string]string{"converged_count": "0", "also_passed": "false"})))
	assert.False(t, announcesShipGates(ev(platev.EventWorkDrafted, nil)))
}

// deletedProject answers for one project as a store does once the project
// is deleted, and reads every other project from the store.
type deletedProject struct {
	platstore.ContentStore
	id string
}

func (d deletedProject) GetProject(ctx context.Context, id string) (*platstore.Project, error) {
	if id == d.id {
		return nil, fmt.Errorf("scan project: %w", sql.ErrNoRows)
	}
	return d.ContentStore.GetProject(ctx, id)
}

// A project deleted after its stream's activity was listed is not
// summarized: no event names it, its records are dropped, and nothing is
// logged, because a deleted project is not a failure. Another project's
// activity in the same pass is summarized as usual.
func TestActivity_ADeletedProjectIsNotSummarized(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	h.s.convergence.Close(ctx) // summarized by hand below
	o := h.s.convergence
	o.activityQuiet = 0
	got := collectActivity(t, h.s.EventBus)
	gone, kept := h.project("gone"), h.project("kept")
	for _, p := range []string{gone, kept} {
		require.NoError(t, h.runs.RecordActivity(ctx, p, "main", bstore.StreamActivity{
			At: time.Now().Add(-time.Minute), Views: 1, State: bstore.ConvergenceRunConverged,
			Drafted: map[string][]string{"fr": {"a.json"}}, DraftedCount: 1,
			Converged: []string{"a.json"}, ConvergedCount: 1, Deliver: true,
		}))
	}
	o.server.ContentStore = deletedProject{ContentStore: o.server.ContentStore, id: gone}

	logs := &leftOutLogRecorder{}
	prev := slog.Default()
	slog.SetDefault(slog.New(logs))
	t.Cleanup(func() { slog.SetDefault(prev) })

	o.summarizeActivity(ctx)

	sum := got.awaitSummary(t, 1)
	assert.Equal(t, kept, sum.ProjectID)
	for _, typ := range activityEventTypes {
		for _, ev := range got.of(typ) {
			assert.NotEqual(t, gone, ev.ProjectID, "%s names the deleted project", typ)
		}
	}
	assert.Zero(t, h.activityRows(gone), "the deleted project's records are dropped")
	logs.mu.Lock()
	defer logs.mu.Unlock()
	for _, r := range logs.records {
		assert.Less(t, r.Level, slog.LevelWarn, "logged %q", r.Message)
	}
}

func TestActivity_ManualDraftsDeliverWithoutWorkMarks(t *testing.T) {
	h := newOutageHarness(t)
	h.s.convergence.Close(context.Background())
	s := h.server(h.s.JobQueue, h.s.EventBus)
	s.convergence.activityQuiet = 100 * time.Millisecond
	s.convergence.StartReconciler()
	t.Cleanup(func() { s.convergence.Close(context.Background()) })
	got := collectActivity(t, h.s.EventBus)
	p := h.project("manual")

	for n, deliver := range []string{"true", "false"} {
		run, started, err := s.convergence.StartRun(t.Context(), p, "main", "cli", nil)
		require.NoError(t, err)
		require.True(t, started)
		require.Equal(t, bstore.ConvergenceRunConverged, h.await(run.ID).State)
		sum := got.awaitSummary(t, n+1)
		assert.Equal(t, run.ID, sum.Data["run_id"])
		assert.Equal(t, endedQuiet, sum.Data["ended"])
		assert.Equal(t, "0", sum.Data["converged_count"])
		assert.Equal(t, deliver, sum.Data["deliver"])
	}
	assert.Len(t, got.of(platev.EventWorkDrafted), 1)
	assert.Empty(t, got.of(platev.EventItemConverged))
}

// A run that drafts and then parks because a few translations fail the
// checks still delivers what it drafted: twelve failing blocks must not hold
// back the rest of the stream (target-language drift never blocks a build).
// The next run queues the failing translations again, changes no target,
// parks on the same failures, and delivers nothing.
func TestActivity_ADraftingRunThatParksOnChecksDelivers(t *testing.T) {
	h := newOutageHarness(t)
	h.s.convergence.Close(context.Background())
	s := h.server(h.s.JobQueue, h.s.EventBus)
	s.convergence.activityQuiet = 100 * time.Millisecond
	s.convergence.StartReconciler()
	t.Cleanup(func() { s.convergence.Close(context.Background()) })
	got := collectActivity(t, h.s.EventBus)
	p := h.project("park-delivers")
	ctx := t.Context()

	// b.json is translated by a person, dropping a term the project keeps,
	// so it fails the checks and no model drafts it again. a.json is not
	// translated, so the run drafts it.
	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	for i, sb := range blocks {
		writeTarget(t, h.s, p, sb.Block.ID, "u-grace", fmt.Sprintf("Phrase numéro %d", i), model.Origin{Kind: model.OriginHuman})
	}
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.Properties = map[string]string{"dnt_terms": "Bravo"}
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	for n, deliver := range []string{"true", "false"} {
		run, started, err := s.convergence.StartRun(ctx, p, "main", "cli", nil)
		require.NoError(t, err)
		require.True(t, started)
		done := h.await(run.ID)
		require.Equal(t, bstore.ConvergenceRunParked, done.State)
		require.Equal(t, convergence.StallChecksFailing, done.StallReason)
		sum := got.awaitSummary(t, n+1)
		assert.Equal(t, run.ID, sum.Data["run_id"])
		assert.Equal(t, endedQuiet, sum.Data["ended"])
		assert.Equal(t, deliver, sum.Data["deliver"], "run %d", n+1)
	}
	// The second run queued b.json's failing translations again, and its jobs
	// left a person's text as it was: drafts that change no target deliver
	// nothing.
	drafted := got.of(platev.EventWorkDrafted)
	require.Len(t, drafted, 2)
	assert.Equal(t, "a.json", drafted[0].Data["items"])
	assert.Equal(t, "b.json", drafted[1].Data["items"])
	after, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	for i, sb := range after {
		assert.Equal(t, fmt.Sprintf("Phrase numéro %d", i), sb.Block.TargetText(model.LocaleFrench))
	}
}

// A view whose drafts changed a target delivers main once its jobs have
// ended: when it converged or parked. A failed or canceled one delivers
// nothing, nor does a branch's, nor a view whose drafts changed no target,
// whatever the stream's coverage says.
func TestActivity_DraftsDeliverWhenTheViewEndedHavingWritten(t *testing.T) {
	wrote := &viewWork{}
	wrote.recordDrafted("fr", []string{"a.json"})
	wrote.act.wrote = true
	for state, deliver := range map[string]bool{
		bstore.ConvergenceRunConverged: true,
		bstore.ConvergenceRunParked:    true,
		bstore.ConvergenceRunFailed:    false,
		bstore.ConvergenceRunCanceled:  false,
	} {
		run := &bstore.ConvergenceRun{State: state, Stream: "main"}
		assert.Equal(t, deliver, viewActivityRecord(run, wrote, nil, nil, 0, 0).Deliver, state)
	}
	branch := &bstore.ConvergenceRun{State: bstore.ConvergenceRunConverged, Stream: "other"}
	assert.False(t, viewActivityRecord(branch, wrote, nil, nil, 0, 0).Deliver)

	unchanged := &viewWork{}
	unchanged.recordDrafted("fr", []string{"a.json"})
	covered := convergence.NewStanding()
	covered.Observe(convergence.Event{Type: convergence.EventLocaleDone, Locale: "fr", Units: 237, Done: 237, ViaAI: 237})
	for _, state := range []string{bstore.ConvergenceRunConverged, bstore.ConvergenceRunParked} {
		run := &bstore.ConvergenceRun{State: state, Stream: "main"}
		assert.False(t, viewActivityRecord(run, unchanged, nil, covered, 0, 0).Deliver,
			"a %s view whose drafts changed no target delivers nothing, whatever its coverage counts", state)
	}
}
