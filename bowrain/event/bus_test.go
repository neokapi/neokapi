package event

import (
	"strconv"
	"sync"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublishSubscribe(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	var received []platev.Event
	var mu sync.Mutex

	bus.Subscribe(platev.EventBlockCreated, func(e platev.Event) {
		mu.Lock()
		received = append(received, e)
		mu.Unlock()
	})

	bus.Publish(platev.Event{Type: platev.EventBlockCreated, Source: "test"})
	bus.Publish(platev.Event{Type: platev.EventBlockUpdated, Source: "test"}) // Should not be received

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(received) == 1
	}, 2*time.Second, 10*time.Millisecond)

	mu.Lock()
	assert.Equal(t, platev.EventBlockCreated, received[0].Type)
	mu.Unlock()
}

// TestSubscribeGroupReceivesAllTypes pins the in-proc bus's group semantics to
// the Redis bus's: a group handler receives EVERY event type and filters
// itself (there is no bus-side type filter on a group subscription). The
// type-dispatching group consumers (convergence-onpush, forge-delivery, audit,
// automations, …) rely on this so compose/dev behaves like production.
func TestSubscribeGroupReceivesAllTypes(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	var mu sync.Mutex
	var types []platev.EventType
	bus.SubscribeGroup("group-a", func(e platev.Event) error {
		mu.Lock()
		types = append(types, e.Type)
		mu.Unlock()
		return nil
	})

	bus.Publish(platev.Event{Type: platev.EventBlockCreated})
	bus.Publish(platev.Event{Type: platev.EventBlockUpdated})

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(types) == 2
	}, 2*time.Second, 10*time.Millisecond)

	mu.Lock()
	assert.ElementsMatch(t, []platev.EventType{platev.EventBlockCreated, platev.EventBlockUpdated}, types)
	mu.Unlock()
}

func TestSubscribeAll(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	var received []platev.Event
	var mu sync.Mutex

	bus.SubscribeAll(func(e platev.Event) {
		mu.Lock()
		received = append(received, e)
		mu.Unlock()
	})

	bus.Publish(platev.Event{Type: platev.EventBlockCreated})
	bus.Publish(platev.Event{Type: platev.EventBlockUpdated})
	bus.Publish(platev.Event{Type: platev.EventProjectCreated})

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(received) == 3
	}, 2*time.Second, 10*time.Millisecond)
}

func TestMultipleSubscribers(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	count := 0
	var mu sync.Mutex

	for range 5 {
		bus.Subscribe(platev.EventBlockCreated, func(e platev.Event) {
			mu.Lock()
			count++
			mu.Unlock()
		})
	}

	bus.Publish(platev.Event{Type: platev.EventBlockCreated})

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return count == 5
	}, 2*time.Second, 10*time.Millisecond)
}

func TestUnsubscribe(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	count := 0
	var mu sync.Mutex

	sub := bus.Subscribe(platev.EventBlockCreated, func(e platev.Event) {
		mu.Lock()
		count++
		mu.Unlock()
	})

	bus.Publish(platev.Event{Type: platev.EventBlockCreated})

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return count == 1
	}, 2*time.Second, 10*time.Millisecond)

	bus.Unsubscribe(sub)

	bus.Publish(platev.Event{Type: platev.EventBlockCreated})

	// After unsubscribe, count should remain 1. Give the bus time to
	// process the event (if it were delivered, count would increase).
	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	assert.Equal(t, 1, count)
	mu.Unlock()
}

// Unsubscribe waits for the handler to finish what was already delivered, which
// is what lets a test read a subscriber's side effects without a deadline.
func TestUnsubscribeDrainsDeliveredEvents(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	const published = 5
	handled := 0
	var mu sync.Mutex
	sub := bus.Subscribe(platev.EventBlockCreated, func(platev.Event) {
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		handled++
		mu.Unlock()
	})

	for range published {
		bus.Publish(platev.Event{Type: platev.EventBlockCreated})
	}
	bus.Unsubscribe(sub)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, published, handled)
}

func TestContextCancellation(t *testing.T) {
	bus := NewChannelEventBus()
	bus.Close() // Close immediately

	// Should not panic.
	bus.Publish(platev.Event{Type: platev.EventBlockCreated})
}

func TestEventIDAndTimestamp(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	var received platev.Event
	var mu sync.Mutex

	bus.Subscribe(platev.EventBlockCreated, func(e platev.Event) {
		mu.Lock()
		received = e
		mu.Unlock()
	})

	bus.Publish(platev.Event{Type: platev.EventBlockCreated})

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return received.ID != ""
	}, 2*time.Second, 10*time.Millisecond)

	mu.Lock()
	assert.False(t, received.Timestamp.IsZero())
	mu.Unlock()
}

// A burst of events, such as those of an import, reaches a subscriber whose
// handler is busy with the first of them: each event once, in their order.
func TestChannelBus_ABurstReachesABusySubscriber(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()
	const events = 5000
	begin, all := make(chan struct{}), make(chan struct{})
	var got []string
	bus.SubscribeGroup("group-a", func(ev platev.Event) error {
		<-begin
		if got = append(got, ev.ID); len(got) == events {
			close(all)
		}
		return nil
	})
	var want []string
	for i := range events {
		want = append(want, strconv.Itoa(i))
		bus.Publish(platev.Event{ID: want[i], Type: platev.EventBlockCreated})
	}
	close(begin)
	select {
	case <-all:
	case <-time.After(30 * time.Second):
		t.Fatal("the subscriber did not get every event")
	}
	assert.Equal(t, want, got)
}

// A subscriber whose handler never returns does not fill the memory: past the
// bound, an event is dropped and counted.
func TestEventQueue_IsBounded(t *testing.T) {
	q := newEventQueue()
	for range maxWaitingEvents {
		require.True(t, q.push(platev.Event{}))
	}
	assert.False(t, q.push(platev.Event{}))
	assert.Len(t, q.take(), maxWaitingEvents)
	assert.True(t, q.push(platev.Event{}), "there is room again")
	q.close()
	assert.Len(t, q.take(), 1, "what waits is still handled after the end")
	assert.Empty(t, q.take())
}
