package server

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

func conceptChanged(ws, concept string) platev.Event {
	return platev.Event{
		ID:          id.New(),
		Type:        knowledge.EventConceptUpdated,
		WorkspaceID: ws,
		Data:        map[string]string{"concept_id": concept},
	}
}

// The queue hands the first delivery of a burst every concept published in
// that workspace, and answers the rest of the burst from what it covered.
func TestRecheckQueue_OneRecheckPerBurst(t *testing.T) {
	q := newRecheckQueue()
	burst := []platev.Event{conceptChanged("ws1", "c1"), conceptChanged("ws1", "c2"), conceptChanged("ws1", "c2")}
	other := conceptChanged("ws2", "c9")
	for _, ev := range append(burst, other) {
		q.note(ev)
	}

	covered, batch := q.take(burst[0], "ws1", "c1")
	require.False(t, covered)
	assert.Equal(t, []string{"c1", "c2"}, batch.concepts, "each concept once, the other workspace left out")
	assert.Len(t, batch.events, 3)
	q.cover(batch)

	for _, ev := range burst[1:] {
		covered, _ := q.take(ev, "ws1", ev.Data["concept_id"])
		assert.True(t, covered, "answered by the recheck that covered it")
	}
	covered, batch = q.take(other, "ws2", "c9")
	assert.False(t, covered, "another workspace's event runs its own recheck")
	assert.Equal(t, []string{"c9"}, batch.concepts)
}

// A recheck that fails covers nothing: each event it held runs again.
func TestRecheckQueue_FailedRecheckCoversNothing(t *testing.T) {
	q := newRecheckQueue()
	a, b := conceptChanged("ws1", "c1"), conceptChanged("ws1", "c2")
	q.note(a)
	q.note(b)
	covered, _ := q.take(a, "ws1", "c1") // the recheck fails: no cover
	require.False(t, covered)
	covered, batch := q.take(b, "ws1", "c2")
	assert.False(t, covered)
	assert.ElementsMatch(t, []string{"c1", "c2"}, batch.concepts)
}

// A fan-out delivery that arrives after the recheck it would have joined does
// not queue its concept again, and the queue forgets events past its TTL.
func TestRecheckQueue_LateNoteAndPrune(t *testing.T) {
	q := newRecheckQueue()
	now := time.Now()
	q.now = func() time.Time { return now }
	a := conceptChanged("ws1", "c1")
	covered, batch := q.take(a, "ws1", "c1")
	require.False(t, covered)
	q.cover(batch)
	q.note(a)
	assert.Empty(t, q.pending, "an event already covered is not queued")

	b := conceptChanged("ws1", "c2")
	q.note(b)
	now = now.Add(recheckQueueTTL + time.Minute)
	q.note(conceptChanged("ws1", "c3"))
	assert.NotContains(t, q.pending, b.ID)
	assert.NotContains(t, q.covered, a.ID)
}

// walkCountingStore counts the walks over a project's blocks: each first page a
// recheck pass reads.
type walkCountingStore struct {
	*bstore.PostgresStore
	mu    sync.Mutex
	walks int
}

func (c *walkCountingStore) GetBlocks(ctx context.Context, q platstore.BlockQuery) ([]*venue.StoredBlock, error) {
	if q.AfterID == "" && q.Limit == platstore.DefaultBlockBatch {
		c.mu.Lock()
		c.walks++
		c.mu.Unlock()
	}
	return c.PostgresStore.GetBlocks(ctx, q)
}

func (c *walkCountingStore) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.walks
}

// A recheck starts when the terms have not changed for a moment, and it checks what
// changed during the wait. It does not wait longer than its limit, nor in a server
// that stops.
func TestRecheckQueue_WaitsForAPauseInTheChanges(t *testing.T) {
	for name, x := range map[string]struct {
		changes int  // how many more concepts change, one during each wait
		stops   bool // the server stops during the first wait
		checked int
		waited  time.Duration
	}{
		"one change":              {changes: 0, checked: 1, waited: recheckQuiet},
		"an import":               {changes: 4, checked: 5, waited: 5 * recheckQuiet},
		"changes without a pause": {changes: 1000, checked: 1 + int(recheckLongestWait/recheckQuiet), waited: recheckLongestWait},
		"the server stops":        {changes: 4, stops: true, checked: 1, waited: 0},
	} {
		t.Run(name, func(t *testing.T) {
			q := newRecheckQueue()
			now := time.Now()
			begun, more := now, x.changes
			q.quiet, q.now = recheckQuiet, func() time.Time { return now }
			q.sleep = func(d time.Duration) bool {
				if x.stops {
					return false
				}
				now = now.Add(d)
				if more > 0 {
					more--
					q.note(conceptChanged("ws1", id.New()))
				}
				q.note(conceptChanged("ws2", "elsewhere"))
				return true
			}
			covered, batch := q.take(conceptChanged("ws1", "c1"), "ws1", "c1")
			assert.False(t, covered)
			assert.Len(t, batch.concepts, x.checked)
			assert.Equal(t, x.waited, now.Sub(begun))
		})
	}
}

// An event that a recheck covered starts another one when more of its workspace is
// pending: the in-process bus drops deliveries when the group is busy, so none of
// the pending events may be delivered.
func TestRecheckQueue_ACoveredEventTakesWhatIsPending(t *testing.T) {
	q := newRecheckQueue()
	a, b, dropped := conceptChanged("ws1", "c1"), conceptChanged("ws1", "c2"), conceptChanged("ws1", "c3")
	q.note(a)
	q.note(b)
	covered, batch := q.take(a, "ws1", "c1")
	require.False(t, covered)
	q.note(dropped) // published during the recheck
	q.cover(batch)

	covered, batch = q.take(b, "ws1", "c2")
	assert.False(t, covered)
	assert.Equal(t, []string{"c3"}, batch.concepts)
	q.cover(batch)
	covered, _ = q.take(b, "ws1", "c2")
	assert.True(t, covered)
}

// The Redis bus delivers an event a second time when its sweep takes one that this
// process has read and not come to yet, and then two deliveries run side by side.
// One recheck answers for all of them.
func TestRecheckQueue_ASecondDeliveryStartsNoRecheck(t *testing.T) {
	q := newRecheckQueue()
	a, b := conceptChanged("ws1", "c1"), conceptChanged("ws1", "c2")
	q.note(a)
	q.note(b)
	var rechecks atomic.Int32
	deliver := func(ev platev.Event, during func()) error {
		return q.run(ev, "ws1", ev.Data["concept_id"], func([]string) error {
			rechecks.Add(1)
			during()
			return nil
		})
	}
	beside := make(chan error, 1)
	require.NoError(t, deliver(a, func() {
		assert.False(t, q.running.TryLock(), "another delivery waits while a recheck runs")
		go func() { beside <- deliver(b, func() {}) }()
	}))
	require.NoError(t, <-beside)
	for _, again := range []platev.Event{a, b, b} {
		require.NoError(t, deliver(again, func() {}))
	}
	assert.EqualValues(t, 1, rechecks.Load())
}

// recheckBurst is a project with three approved translations, and the events of
// three concepts, two of which forbid a word of one translation each.
type recheckBurst struct {
	projID  string
	ids     map[string]string // by source text
	events  []platev.Event
	counter *walkCountingStore
}

func newRecheckBurst(t *testing.T, s *Server, wsID string) recheckBurst {
	t.Helper()
	ctx := t.Context()

	b1 := reviewedBlock("b1", "Use the app", "Utiliser l'application")
	b2 := reviewedBlock("b2", "Delete the file", "Effacer le fichier")
	b3 := reviewedBlock("b3", "Hello", "Bonjour")
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{b1, b2, b3})

	tb, err := s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, err)
	forbid := func(en, fr, instead string) string {
		cid := id.New()
		require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
			ID:     cid,
			Source: termtypes.TermSourceTerminology,
			Terms: []termtypes.Term{
				{Text: en, Locale: "en", Status: model.TermApproved},
				{Text: fr, Locale: "fr", Status: model.TermForbidden},
				{Text: instead, Locale: "fr", Status: model.TermPreferred},
			},
		}))
		return cid
	}
	concepts := []string{
		forbid("use", "utiliser", "employer"),
		forbid("delete", "effacer", "supprimer"),
		forbid("close", "clore", "fermer"),
	}

	pg, ok := s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	counter := &walkCountingStore{PostgresStore: pg}
	s.ContentStore = counter

	var events []platev.Event
	for _, cid := range concepts {
		events = append(events, conceptChanged(wsID, cid))
	}
	return recheckBurst{projID: projID, ids: ids, events: events, counter: counter}
}

// assertOnePass waits until every event is handled, and asserts that one pass over
// the project pulled back both violating translations.
func (b recheckBurst) assertOnePass(t *testing.T, s *Server) {
	t.Helper()
	for _, ev := range b.events {
		require.NoError(t, awaitRecheck(t, s, ev.ID))
	}
	assert.Equal(t, 1, b.counter.count(), "one pass over the project for the whole burst")
	assert.Equal(t, model.TargetStatusDraft, frStatus(t, s, b.projID, b.ids["Use the app"]))
	assert.Equal(t, model.TargetStatusDraft, frStatus(t, s, b.projID, b.ids["Delete the file"]))
	assert.Equal(t, model.TargetStatusEstablished, frStatus(t, s, b.projID, b.ids["Hello"]))
}

// A burst of concept events, as a change-set merge publishes, reads the
// project once, and every violating target of every concept in it is pulled
// back.
func TestReviewRecheck_BurstOfConceptsReadsTheProjectOnce(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	burst := newRecheckBurst(t, s, wsID)

	// The fan-out hears a merge's events as they are published, before the
	// group delivers the first. Noting them here pins that order.
	for _, ev := range burst.events {
		s.recheckQueue.note(ev)
	}
	for _, ev := range burst.events {
		s.EventBus.Publish(ev)
	}
	burst.assertOnePass(t, s)
}

// An import writes its concepts one after another. Each one here is published
// while the recheck waits for a pause, and the project is still read once.
func TestReviewRecheck_AnImportReadsTheProjectOnce(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	burst := newRecheckBurst(t, s, wsID)

	q := s.recheckQueue
	var waited atomic.Int64
	begun, rest := time.Now(), burst.events[1:]
	q.quiet = recheckQuiet
	q.now = func() time.Time { return begun.Add(time.Duration(waited.Load())) }
	q.sleep = func(d time.Duration) bool {
		if len(rest) > 0 {
			waited.Add(int64(d / 2))
			q.note(rest[0])
			s.EventBus.Publish(rest[0])
			rest = rest[1:]
			return true
		}
		waited.Add(int64(d))
		return true
	}
	s.EventBus.Publish(burst.events[0])
	burst.assertOnePass(t, s)
}
