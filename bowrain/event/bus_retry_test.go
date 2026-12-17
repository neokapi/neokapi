package event

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/observe"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// quickBus is a channel bus whose group retries wait a millisecond, or delays
// when given.
func quickBus(delays ...time.Duration) *ChannelEventBus {
	b := NewChannelEventBus()
	b.retryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	if len(delays) > 0 {
		b.retryDelays = delays
	}
	return b
}

// A group handler that fails is retried until it succeeds, and the event is
// handled.
func TestChannelBus_RetriesAFailedGroupHandler(t *testing.T) {
	bus := quickBus()
	defer bus.Close()

	var calls atomic.Int32
	handled := make(chan string, 1)
	bus.SubscribeGroup("g", func(ev platev.Event) error {
		if calls.Add(1) <= 2 {
			return errors.New("the database is briefly unavailable")
		}
		handled <- ev.ID
		return nil
	})
	bus.Publish(platev.Event{ID: "evt-retry", Type: platev.EventBlockCreated})

	select {
	case id := <-handled:
		assert.Equal(t, "evt-retry", id)
	case <-time.After(5 * time.Second):
		t.Fatal("the event was never handled")
	}
	assert.Equal(t, int32(3), calls.Load(), "two failures, then the delivery that took")
}

// An event whose handler fails on every retry is a dead letter: counted, and
// handed to no further retry. A retry that waits is cut short when the
// subscription closes, and runs once more.
func TestChannelBus_DeadLettersAnEventThatFailsEveryRetry(t *testing.T) {
	before := testutil.ToFloat64(observe.EventsDeadLetteredTotal.WithLabelValues("g-dead", string(platev.EventBlockCreated)))
	bus := quickBus(time.Millisecond, time.Hour)

	var calls atomic.Int32
	sub := bus.SubscribeGroup("g-dead", func(platev.Event) error {
		calls.Add(1)
		return errors.New("always fails")
	})
	bus.Publish(platev.Event{ID: "evt-dead", Type: platev.EventBlockCreated})
	require.Eventually(t, func() bool { return calls.Load() == 2 }, 5*time.Second, time.Millisecond,
		"the first delivery and the first retry run; the second retry waits an hour")

	done := make(chan struct{})
	go func() { bus.Unsubscribe(sub); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("unsubscribing waited out the retry's delay")
	}
	assert.Equal(t, int32(3), calls.Load(), "closing runs the waiting retry once more")
	after := testutil.ToFloat64(observe.EventsDeadLetteredTotal.WithLabelValues("g-dead", string(platev.EventBlockCreated)))
	assert.Equal(t, before+1, after)
	bus.Close()
}

// A failed delivery is retried beside the subscriber's channel, which keeps
// draining: events published after it are handled while it waits.
func TestChannelBus_ARetryDoesNotHoldBackLaterEvents(t *testing.T) {
	bus := quickBus(time.Hour)
	defer bus.Close()

	var mu sync.Mutex
	var handled []string
	bus.SubscribeGroup("g-order", func(ev platev.Event) error {
		if ev.ID == "evt-fails" {
			return errors.New("fails")
		}
		mu.Lock()
		handled = append(handled, ev.ID)
		mu.Unlock()
		return nil
	})
	bus.Publish(platev.Event{ID: "evt-fails", Type: platev.EventBlockCreated})
	for _, id := range []string{"evt-1", "evt-2"} {
		bus.Publish(platev.Event{ID: id, Type: platev.EventBlockCreated})
	}
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(handled) == 2
	}, 5*time.Second, time.Millisecond)
}

// failOnce is a bus whose consumer groups each fail their first delivery, as
// a write that timed out under load does.
type failOnce struct {
	*ChannelEventBus
	mu     sync.Mutex
	failed map[string]bool
}

func (b *failOnce) SubscribeGroup(group string, handler platev.GroupHandler) *platev.Subscription {
	return b.ChannelEventBus.SubscribeGroup(group, func(ev platev.Event) error {
		b.mu.Lock()
		first := !b.failed[group]
		b.failed[group] = true
		b.mu.Unlock()
		if first {
			return errors.New("the write timed out")
		}
		return handler(ev)
	})
}

// The audit entry and the feed activity of an event whose first delivery to
// each failed still land.
func TestChannelBus_AuditAndActivityLandAfterAFailedDelivery(t *testing.T) {
	db := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	bus := &failOnce{ChannelEventBus: quickBus(), failed: map[string]bool{}}
	defer bus.Close()
	activities := bstore.NewActivityStore(db.DB)
	audit := NewAuditLogger(db.DB, bus)
	recorder := NewActivityRecorder(activities, bus)

	bus.Publish(platev.Event{
		ID:          "evt-landed",
		Type:        platev.EventProjectCreated,
		ProjectID:   "proj-1",
		WorkspaceID: "ws-1",
		Actor:       "user-1",
		Data:        map[string]string{"actor_name": "Alice", "name": "Harbour", "workspace_slug": "ws-1"},
	})
	audit.Close()
	recorder.Close()

	assert.Equal(t, 1, countAuditRows(t, db.DB, "ws-1"), "the audit entry lands")
	result, err := activities.List(t.Context(), bstore.ActivityQuery{WorkspaceID: "ws-1"})
	require.NoError(t, err)
	require.Len(t, result.Activities, 1, "the activity lands")
	assert.Contains(t, result.Activities[0].Summary, "Harbour")
}

// A group handler that panics on the first delivery is retried like one that
// returned an error.
func TestChannelBus_RetriesAGroupHandlerThatPanics(t *testing.T) {
	bus := quickBus()
	defer bus.Close()

	var calls atomic.Int32
	handled := make(chan string, 1)
	bus.SubscribeGroup("g-panic", func(ev platev.Event) error {
		if calls.Add(1) == 1 {
			panic("nil map write")
		}
		handled <- ev.ID
		return nil
	})
	bus.Publish(platev.Event{ID: "evt-panic", Type: platev.EventBlockCreated})

	select {
	case id := <-handled:
		assert.Equal(t, "evt-panic", id)
	case <-time.After(5 * time.Second):
		t.Fatal("the event was never handled again")
	}
}
