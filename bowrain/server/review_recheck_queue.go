package server

import (
	"slices"
	"sync"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/knowledge"
)

// recheckQueue lets one review recheck stand for a burst of concept changes.
//
// A change-set merge publishes one concept event per concept, and each
// recheck reads every governed project of the workspace.
//
// The queue hears each concept event from a fan-out subscription as it is
// published. When the group delivers one, the recheck takes every concept of
// that workspace whose event is pending and checks them in one pass. The other
// events it covered are then answered from the queue.
//
// An event is acknowledged only after a recheck that started after it was
// published has completed with its concept in it. That recheck read the
// changed concept, because the event follows the commit. A failed recheck
// covers nothing. The queue lives in memory and only saves work: after a
// restart, or when the fan-out misses an event, the event runs its own
// recheck.
type recheckQueue struct {
	mu      sync.Mutex
	pending map[string]queuedConcept // by event id: published, not yet covered
	covered map[string]time.Time     // by event id: covered by a completed recheck
	now     func() time.Time
}

// queuedConcept is one concept event the queue has seen published.
type queuedConcept struct {
	workspace string
	concept   string
	seen      time.Time
}

// recheckQueueTTL bounds how long the queue remembers an event. An event this
// process never receives from the group (another instance took it) would
// otherwise stay forever. Forgetting one early costs a recheck, never a miss.
const recheckQueueTTL = 30 * time.Minute

func newRecheckQueue() *recheckQueue {
	return &recheckQueue{
		pending: map[string]queuedConcept{},
		covered: map[string]time.Time{},
		now:     time.Now,
	}
}

// recheckConceptOf reports the workspace and concept a concept event names, and
// whether it is one the recheck handles.
func recheckConceptOf(ev platev.Event) (workspace, concept string, ok bool) {
	switch ev.Type {
	case knowledge.EventConceptCreated, knowledge.EventConceptUpdated, knowledge.EventConceptTermStatusChanged:
	default:
		return "", "", false
	}
	workspace, concept = ev.WorkspaceID, ev.Data["concept_id"]
	if ev.ID == "" || workspace == "" || concept == "" {
		return "", "", false
	}
	return workspace, concept, true
}

// note records a concept event as published. It is the fan-out handler.
func (q *recheckQueue) note(ev platev.Event) {
	ws, concept, ok := recheckConceptOf(ev)
	if !ok {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	q.prune(now)
	if _, done := q.covered[ev.ID]; done {
		return
	}
	q.pending[ev.ID] = queuedConcept{workspace: ws, concept: concept, seen: now}
}

// recheckBatch is the events one recheck answers for, and the concepts it
// checks.
type recheckBatch struct {
	events   []string
	concepts []string
}

// take answers whether a completed recheck already covered ev. When none has,
// it returns the batch a recheck run now covers: ev and every pending event
// of the same workspace, with their concepts in order and once each.
func (q *recheckQueue) take(ev platev.Event, workspace, concept string) (covered bool, batch recheckBatch) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, done := q.covered[ev.ID]; done {
		delete(q.covered, ev.ID)
		return true, recheckBatch{}
	}
	batch.events = append(batch.events, ev.ID)
	concepts := map[string]bool{concept: true}
	for id, p := range q.pending {
		if id == ev.ID || p.workspace != workspace {
			continue
		}
		batch.events = append(batch.events, id)
		concepts[p.concept] = true
	}
	for c := range concepts {
		batch.concepts = append(batch.concepts, c)
	}
	slices.Sort(batch.concepts)
	return false, batch
}

// cover records that a recheck covering the batch has completed. The event
// that ran it is remembered too, so a fan-out delivery that arrives after the
// recheck does not queue its concept for a second check.
func (q *recheckQueue) cover(batch recheckBatch) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	for _, id := range batch.events {
		delete(q.pending, id)
		q.covered[id] = now
	}
}

// prune forgets events older than recheckQueueTTL. The caller holds mu.
func (q *recheckQueue) prune(now time.Time) {
	for id, p := range q.pending {
		if now.Sub(p.seen) > recheckQueueTTL {
			delete(q.pending, id)
		}
	}
	for id, at := range q.covered {
		if now.Sub(at) > recheckQueueTTL {
			delete(q.covered, id)
		}
	}
}
