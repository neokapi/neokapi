package server

import (
	"context"
	"sync"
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

// A burst of concept events, as a change-set merge publishes, reads the
// project once, and every violating target of every concept in it is pulled
// back.
func TestReviewRecheck_BurstOfConceptsReadsTheProjectOnce(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	ctx := context.Background()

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

	// The fan-out hears a merge's events as they are published, before the
	// group delivers the first. Noting them here pins that order.
	var events []platev.Event
	for _, cid := range concepts {
		ev := conceptChanged(wsID, cid)
		events = append(events, ev)
		s.recheckQueue.note(ev)
	}
	for _, ev := range events {
		s.EventBus.Publish(ev)
	}
	for _, ev := range events {
		require.NoError(t, awaitRecheck(t, s, ev.ID))
	}

	assert.Equal(t, 1, counter.count(), "one pass over the project for the whole burst")
	assert.Equal(t, model.TargetStatusDraft, frStatus(t, s, projID, ids["Use the app"]))
	assert.Equal(t, model.TargetStatusDraft, frStatus(t, s, projID, ids["Delete the file"]))
	assert.Equal(t, model.TargetStatusEstablished, frStatus(t, s, projID, ids["Hello"]))
}
