package event

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/core/id"
)

// Verify ChannelEventBus implements EventBus at compile time.
var _ platev.EventBus = (*ChannelEventBus)(nil)

// ChannelEventBus is an in-process EventBus implementation. Each subscriber gets
// its own goroutine and its own queue, so a slow handler delays no other one and
// never the publisher.
//
// A consumer group's handler that fails is retried with backoff
// (groupRetryDelays), on a goroutine of its own so the subscriber keeps
// draining its queue. An event whose handler still fails after the last
// retry, or when the subscription closes, is a dead letter: logged at error
// level, counted (observe.EventsDeadLetteredTotal) and reported to Sentry.
//
// It is not durable, and it is the default for a self-hosted single instance.
// A queue grows with what waits in it, so a burst such as an import of terms,
// which publishes one event for each concept at once, reaches every subscriber.
// A subscriber that falls further behind than maxWaitingEvents loses events
// outright: there is no pending list to reclaim from and no position to resume
// from, so a restart loses whatever was still waiting. Every drop is counted
// (observe.EventsDroppedTotal) and logged, because the counter is the only
// evidence it happened. A deployment that must not lose events — audit trails,
// convergence triggers, delivery — runs the Redis bus, where a consumer group
// keeps its position across restarts and an unacknowledged entry is redelivered.
type ChannelEventBus struct {
	mu          sync.RWMutex
	subscribers map[string]*subscriber
	closed      bool
	// retryDelays is how long a group's failed delivery waits before each
	// retry (groupRetryDelays).
	retryDelays []time.Duration
}

type subscriber struct {
	sub   *platev.Subscription
	queue *eventQueue
	done  chan struct{}
	retry *retrier // nil for a subscription that is not a group's
}

// maxWaitingEvents bounds the events one subscriber can have waiting, beside those
// its goroutine has taken. It is far more than one request publishes, and stops a
// handler that never returns from filling the memory.
const maxWaitingEvents = 1 << 16

// eventQueue is the events one subscriber has still to handle, in the order they
// were published.
type eventQueue struct {
	mu      sync.Mutex
	changed *sync.Cond
	waiting []platev.Event
	closed  bool
}

func newEventQueue() *eventQueue {
	q := &eventQueue{}
	q.changed = sync.NewCond(&q.mu)
	return q
}

// push adds an event, and reports false when the queue is full.
func (q *eventQueue) push(ev platev.Event) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.waiting) >= maxWaitingEvents {
		return false
	}
	q.waiting = append(q.waiting, ev)
	q.changed.Signal()
	return true
}

// take waits for events and returns all that are waiting. It returns none once
// the queue is closed and empty.
func (q *eventQueue) take() []platev.Event {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.waiting) == 0 && !q.closed {
		q.changed.Wait()
	}
	out := q.waiting
	q.waiting = nil
	return out
}

// close ends the queue: take returns what is still waiting, and then nothing.
func (q *eventQueue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.changed.Signal()
}

// groupRetryDelays are the waits before each retry of a group handler that
// failed: four retries over about twenty seconds, enough to outlast a
// database that is briefly slow or a connection pool that is briefly full.
var groupRetryDelays = []time.Duration{250 * time.Millisecond, time.Second, 4 * time.Second, 15 * time.Second}

// maxPendingRetries bounds the deliveries one group retries at a time. A
// failure beyond it is a dead letter at once, so a handler that fails on
// every event cannot grow goroutines without limit.
const maxPendingRetries = 1024

// NewChannelEventBus creates a new ChannelEventBus.
func NewChannelEventBus() *ChannelEventBus {
	return &ChannelEventBus{
		subscribers: make(map[string]*subscriber),
		retryDelays: groupRetryDelays,
	}
}

// retrier retries one consumer group's failed deliveries.
type retrier struct {
	group   string
	handler platev.GroupHandler
	delays  []time.Duration
	stop    chan struct{}
	wg      sync.WaitGroup
	mu      sync.Mutex
	pending int
}

// deliver runs the handler once and hands a failure to a retry goroutine.
func (r *retrier) deliver(ev platev.Event) {
	err := r.call(ev)
	if err == nil {
		return
	}
	r.mu.Lock()
	if r.pending >= maxPendingRetries {
		r.mu.Unlock()
		r.deadLetter(ev, len(r.delays)+1, fmt.Errorf("%d deliveries already awaiting retry: %w", maxPendingRetries, err))
		return
	}
	r.pending++
	r.wg.Add(1)
	r.mu.Unlock()
	slog.Warn("event bus retrying a failed group handler", "group", r.group, "event_id", ev.ID, "event_type", ev.Type, "error", err)
	go r.retry(ev, err)
}

// retry runs the handler again after each delay until it succeeds. When the
// subscription closes, the remaining wait is cut short and the handler runs
// once more. An event that still fails is a dead letter.
func (r *retrier) retry(ev platev.Event, err error) {
	defer func() {
		r.mu.Lock()
		r.pending--
		r.mu.Unlock()
		r.wg.Done()
	}()
	attempts := 1
	for _, d := range r.delays {
		t := time.NewTimer(d)
		stopping := false
		select {
		case <-t.C:
		case <-r.stop:
			t.Stop()
			stopping = true
		}
		attempts++
		if err = r.call(ev); err == nil {
			return
		}
		if stopping {
			break
		}
	}
	r.deadLetter(ev, attempts, err)
}

// call runs the handler. A handler that panics has failed.
func (r *retrier) call(ev platev.Event) error {
	return dispatchEvent(context.Background(), r.handler, ev)
}

// deadLetter records an event the group's handler did not take.
func (r *retrier) deadLetter(ev platev.Event, attempts int, err error) {
	observe.EventsDeadLetteredTotal.WithLabelValues(r.group, string(ev.Type)).Inc()
	slog.Error("event bus dead-lettered an event: group handler failed after every retry",
		"group", r.group, "event_id", ev.ID, "event_type", ev.Type, "attempts", attempts, "error", err)
	observe.CaptureError(fmt.Errorf("event bus: group %s dead-lettered event %s (%s) after %d attempts: %w", r.group, ev.ID, ev.Type, attempts, err),
		ev.ID, map[string]string{"group": r.group, "event_type": string(ev.Type), "bus": "in-process"})
}

// close cuts every pending wait short and returns once each retry is done.
func (r *retrier) close() {
	close(r.stop)
	r.wg.Wait()
}

// Publish sends an event to all matching subscribers.
func (b *ChannelEventBus) Publish(ev platev.Event) {
	if ev.ID == "" {
		ev.ID = id.New()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.closed {
		return
	}

	for _, s := range b.subscribers {
		if s.sub.EventType == "" || s.sub.EventType == ev.Type {
			if !s.queue.push(ev) {
				observe.EventsDroppedTotal.WithLabelValues(string(ev.Type)).Inc()
				slog.Warn("event bus dropping event: queue full", "event_id", ev.ID, "event_type", ev.Type, "subscriber_id", s.sub.ID)
			}
		}
	}
}

// Subscribe registers a handler for a specific event type.
func (b *ChannelEventBus) Subscribe(eventType platev.EventType, handler platev.EventHandler) *platev.Subscription {
	sub := &platev.Subscription{
		ID:        id.New(),
		EventType: eventType,
		Handler:   handler,
	}
	b.addSubscriber(sub)
	return sub
}

// SubscribeGroup registers a handler with a named consumer group.
// For ChannelEventBus, group is stored but all subscribers still receive all events
// (no competing consumer semantics in-process).
//
// A handler error is retried with backoff, and an event still failing after
// the last retry is a dead letter (ChannelEventBus). The retries live in
// memory: a restart loses them, which is the durability difference between
// the in-process default and Redis.
func (b *ChannelEventBus) SubscribeGroup(group string, handler platev.GroupHandler) *platev.Subscription {
	r := &retrier{group: group, handler: handler, delays: b.retryDelays, stop: make(chan struct{})}
	sub := &platev.Subscription{
		ID:      id.New(),
		Group:   group,
		Handler: r.deliver,
	}
	b.add(sub, r)
	return sub
}

// SubscribeAll registers a handler for all events.
func (b *ChannelEventBus) SubscribeAll(handler platev.EventHandler) *platev.Subscription {
	sub := &platev.Subscription{
		ID:      id.New(),
		Handler: handler,
	}
	b.addSubscriber(sub)
	return sub
}

func (b *ChannelEventBus) addSubscriber(sub *platev.Subscription) {
	b.add(sub, nil)
}

func (b *ChannelEventBus) add(sub *platev.Subscription, retry *retrier) {
	s := &subscriber{
		sub:   sub,
		queue: newEventQueue(),
		done:  make(chan struct{}),
		retry: retry,
	}

	go func() {
		defer close(s.done)
		for evs := s.queue.take(); len(evs) > 0; evs = s.queue.take() {
			for _, ev := range evs {
				dispatchFanout(context.Background(), sub.Handler, ev)
			}
		}
	}()

	b.mu.Lock()
	defer b.mu.Unlock()
	b.subscribers[sub.ID] = s
}

// Unsubscribe removes a subscription and stops its goroutine. It returns once
// the handler has finished every event already delivered to the subscription,
// a group's pending retries included (each runs once more at once), so a
// caller that published before unsubscribing can read the handler's side
// effects without waiting on a clock.
func (b *ChannelEventBus) Unsubscribe(sub *platev.Subscription) {
	b.mu.Lock()
	s, ok := b.subscribers[sub.ID]
	if ok {
		delete(b.subscribers, sub.ID)
	}
	b.mu.Unlock()

	if ok {
		s.stop()
	}
}

// stop closes the subscriber's queue and returns once its goroutine and
// any pending retries are done.
func (s *subscriber) stop() {
	s.queue.close()
	<-s.done
	if s.retry != nil {
		s.retry.close()
	}
}

// Close shuts down all subscribers.
func (b *ChannelEventBus) Close() {
	b.mu.Lock()
	b.closed = true
	subs := make([]*subscriber, 0, len(b.subscribers))
	for _, s := range b.subscribers {
		subs = append(subs, s)
	}
	b.subscribers = make(map[string]*subscriber)
	b.mu.Unlock()

	for _, s := range subs {
		s.stop()
	}
}
