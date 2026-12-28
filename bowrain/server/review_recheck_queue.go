package server

import (
	"maps"
	"slices"
	"sync"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/knowledge"
)

// recheckQueue lets one review recheck stand for a burst of concept changes.
//
// A change-set merge and an import publish one concept event per concept, and
// each recheck reads every governed project of the workspace.
//
// The queue hears each concept event from a fan-out subscription as it is
// published. When the group delivers one, the recheck waits until the
// workspace's terms have not changed for a moment (pause), then takes every
// concept of that workspace whose event is pending and checks them in one pass.
// The other events it covered are then answered from the queue. An import writes
// its concepts one after another, so without the wait it would start a pass for
// each few of them.
//
// An event is acknowledged only after a recheck that started after it was
// published has completed with its concept in it. That recheck read the
// changed concept, because the event follows the commit. A failed recheck
// covers nothing. The queue lives in memory and only saves work: after a
// restart, or when the fan-out misses an event, the event runs its own
// recheck.
type recheckQueue struct {
	running sync.Mutex // locked for one recheck, from its wait to its end

	mu      sync.Mutex               // guards the fields below, down to pruned
	pending map[string]queuedConcept // by event id: published, not yet covered
	covered map[string]time.Time     // by event id: covered by a completed recheck
	last    map[string]time.Time     // by workspace: when its last new event was heard
	pruned  time.Time                // when prune last went through them
	now     func() time.Time

	// quiet is how long a workspace's terms must not have changed before a
	// recheck starts. Zero waits for nothing.
	quiet time.Duration
	// sleep waits for a time, and returns false when the server stops.
	sleep func(time.Duration) bool
}

// queuedConcept is one concept event the queue has seen published.
type queuedConcept struct {
	workspace string
	concept   string
	seen      time.Time
}

const (
	// recheckQueueTTL bounds how long the queue remembers an event. An event this
	// process never receives from the group (another instance took it) would
	// otherwise stay forever. Forgetting one early costs a recheck, never a miss.
	recheckQueueTTL = 30 * time.Minute
	// recheckQueuePrune is the least time between two passes that forget old
	// events. An import publishes thousands of events, and a pass reads every one
	// that the queue has.
	recheckQueuePrune = time.Minute
	// recheckQuiet is the quiet of a server's queue, longer than an import usually
	// takes between two concepts. A longer gap costs one more recheck.
	recheckQuiet = 2 * time.Second
	// recheckLongestWait is the longest a recheck waits while the terms go on
	// changing. The Redis bus gives a delivery that is a minute old to another
	// consumer, so the wait ends well before that.
	recheckLongestWait = 30 * time.Second
)

func newRecheckQueue() *recheckQueue {
	return &recheckQueue{
		pending: map[string]queuedConcept{},
		covered: map[string]time.Time{},
		last:    map[string]time.Time{},
		now:     time.Now,
		sleep: func(d time.Duration) bool {
			time.Sleep(d)
			return true
		},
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
	if _, held := q.pending[ev.ID]; held {
		return
	}
	q.pending[ev.ID] = queuedConcept{workspace: ws, concept: concept, seen: now}
	q.last[ws] = now
}

// run handles one delivery of a concept event: it calls recheck with the concepts to
// check, unless a completed recheck covered them. One recheck runs at a time. The
// bus can deliver two events of a burst side by side, and the second one waits here
// for the recheck that covers it.
func (q *recheckQueue) run(ev platev.Event, workspace, concept string, recheck func(concepts []string) error) error {
	q.running.Lock()
	defer q.running.Unlock()
	covered, batch := q.take(ev, workspace, concept)
	if covered {
		return nil
	}
	if err := recheck(batch.concepts); err != nil {
		return err
	}
	q.cover(batch)
	return nil
}

// recheckBatch is the events one recheck answers for, and the concepts it
// checks.
type recheckBatch struct {
	events   []string
	concepts []string
}

// take answers whether a completed recheck already covered ev. When none has,
// it waits for a pause in the changes and returns the batch a recheck run now
// covers: ev and every pending event of the same workspace, with their concepts
// in order and once each.
//
// The in-process bus drops the deliveries that a busy group has no room for, so
// a covered event also starts a recheck when other events of its workspace are
// still pending. Their own deliveries can be missing.
func (q *recheckQueue) take(ev platev.Event, workspace, concept string) (covered bool, batch recheckBatch) {
	q.note(ev)
	if q.answered(ev.ID, workspace) {
		return true, recheckBatch{}
	}
	q.pause(workspace)

	q.mu.Lock()
	defer q.mu.Unlock()
	concepts := map[string]bool{}
	if _, done := q.covered[ev.ID]; !done {
		batch.events = append(batch.events, ev.ID)
		concepts[concept] = true
	}
	for id, p := range q.pending {
		if id == ev.ID || p.workspace != workspace {
			continue
		}
		batch.events = append(batch.events, id)
		concepts[p.concept] = true
	}
	if len(batch.events) == 0 {
		return true, recheckBatch{} // another delivery's recheck covered all of it during the wait
	}
	batch.concepts = slices.Sorted(maps.Keys(concepts))
	return false, batch
}

// answered reports whether a completed recheck covered the event and nothing else
// of the workspace is pending. The event stays covered, because the Redis bus can
// deliver one twice: its sweep takes events that this process has read and not
// come to yet.
func (q *recheckQueue) answered(event, workspace string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, done := q.covered[event]; !done {
		return false
	}
	for _, p := range q.pending {
		if p.workspace == workspace {
			return false
		}
	}
	return true
}

// pause waits until no concept of the workspace has changed for quiet, at most
// recheckLongestWait, and not once the server stops.
func (q *recheckQueue) pause(workspace string) {
	begun := q.now()
	for {
		q.mu.Lock()
		last := q.last[workspace]
		q.mu.Unlock()
		now := q.now()
		left := min(q.quiet-now.Sub(last), recheckLongestWait-now.Sub(begun))
		if left <= 0 || !q.sleep(left) {
			return
		}
	}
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

// prune forgets events older than recheckQueueTTL, at most once in
// recheckQueuePrune. The caller holds mu.
func (q *recheckQueue) prune(now time.Time) {
	if now.Sub(q.pruned) < recheckQueuePrune {
		return
	}
	q.pruned = now
	old := func(at time.Time) bool { return now.Sub(at) > recheckQueueTTL }
	maps.DeleteFunc(q.pending, func(_ string, p queuedConcept) bool { return old(p.seen) })
	maps.DeleteFunc(q.covered, func(_ string, at time.Time) bool { return old(at) })
	maps.DeleteFunc(q.last, func(_ string, at time.Time) bool { return old(at) })
}
