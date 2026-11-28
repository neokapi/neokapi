package event

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// redisAdmin is a client for the test's own questions to the server.
func redisAdmin(t *testing.T, url string) *redis.Client {
	t.Helper()
	opts, err := redis.ParseURL(url)
	require.NoError(t, err)
	admin := redis.NewClient(opts)
	t.Cleanup(func() { _ = admin.Close() })
	return admin
}

// busConns counts the connections bus holds on the server, by what each is
// doing: "xreadgroup" and "xread" are blocking readers.
func busConns(t *testing.T, admin *redis.Client, bus *RedisEventBus) (total int, byCmd map[string]int) {
	t.Helper()
	list, err := admin.ClientList(context.Background()).Result()
	require.NoError(t, err)
	byCmd = map[string]int{}
	for line := range strings.SplitSeq(list, "\n") {
		if !strings.Contains(line, bus.consumerID) {
			continue
		}
		total++
		for field := range strings.FieldsSeq(line) {
			if cmd, ok := strings.CutPrefix(field, "cmd="); ok {
				byCmd[cmd]++
			}
		}
	}
	return total, byCmd
}

// awaitReadersBlocked waits until every one of the bus's readers sits in its
// blocking read, which is the state an idle server is in.
func awaitReadersBlocked(t *testing.T, admin *redis.Client, bus *RedisEventBus, groups int) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, byCmd := busConns(t, admin, bus)
		return byCmd["xreadgroup"] == groups && byCmd["xread"] == 1
	}, 20*time.Second, 20*time.Millisecond, "the readers never all reached their blocking read")
}

// The server holds more blocking readers than its pool had connections: each
// consumer group and each fan-out subscription read with a five second block.
// A publish on a quiet stream then waited for a reader to give its connection
// up, and with enough readers every publish timed out. Readers and the
// publisher hold connections of their own, so an event is on the stream one
// round trip after Publish, however many readers there are.
func TestRedisPublishDoesNotWaitForBlockingReaders(t *testing.T) {
	url := startRedis(t)
	admin := redisAdmin(t, url)
	// The pool production ran with: ten connections for each of two CPUs.
	bus := newRedisBusAt(t, url+"?pool_size=20")

	const groups, fanouts = 24, 8
	for i := range groups {
		bus.SubscribeGroup(fmt.Sprintf("group-%d", i), func(platev.Event) error { return nil })
	}
	got := make(chan platev.Event, 64)
	for range fanouts {
		bus.SubscribeAll(func(ev platev.Event) { got <- ev })
	}

	for i := range 3 {
		awaitReadersBlocked(t, admin, bus, groups)
		start := time.Now()
		bus.Publish(platev.Event{Type: platev.EventBlockUpdated, ProjectID: "p"})
		for range fanouts {
			waitEvent(t, got, 5*time.Second)
		}
		assert.Less(t, time.Since(start), time.Second,
			"publish %d waited for a blocking reader's connection", i)
	}
}

// The connections a bus holds are counted by its readers and capped by its
// command pool: one for each consumer group, one for every fan-out
// subscription together, one for the publisher, and at most the command
// pool's ceiling for the rest.
func TestRedisBusConnectionCeiling(t *testing.T) {
	url := startRedis(t)
	admin := redisAdmin(t, url)
	bus := newRedisBusAt(t, url)

	const groups, fanouts = 5, 40
	for i := range groups {
		bus.SubscribeGroup(fmt.Sprintf("group-%d", i), func(platev.Event) error { return nil })
	}
	var delivered atomic.Int64
	for range fanouts {
		bus.SubscribeAll(func(platev.Event) { delivered.Add(1) })
	}
	awaitReadersBlocked(t, admin, bus, groups)

	// A burst of publishes from many callers at once still fits the ceiling.
	done := make(chan struct{})
	for range 4 * commandPoolSize {
		go func() {
			bus.Publish(platev.Event{Type: "test.burst"})
			done <- struct{}{}
		}()
	}
	for range 4 * commandPoolSize {
		<-done
	}
	total, byCmd := busConns(t, admin, bus)
	assert.LessOrEqual(t, total, commandPoolSize+groups+2, "connections by command: %v", byCmd)
	assert.LessOrEqual(t, byCmd["xread"], 1, "every fan-out subscription shares one tail reader")
	require.Eventually(t, func() bool { return delivered.Load() == 4*commandPoolSize*fanouts },
		10*time.Second, 20*time.Millisecond, "every fan-out subscription receives every event")
}

// pauseWrites makes the server hold every write until the returned func is
// called, which is how a Redis that does not answer looks to a publisher.
func pauseWrites(t *testing.T, admin *redis.Client) (resume func()) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, admin.Do(ctx, "CLIENT", "PAUSE", "60000", "WRITE").Err())
	done := false
	resume = func() {
		if !done {
			done = true
			require.NoError(t, admin.Do(ctx, "CLIENT", "UNPAUSE").Err())
		}
	}
	t.Cleanup(resume)
	return resume
}

// captureLogs sends the default logger to a buffer for the rest of the test.
func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()
	var logs syncBuffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &logs
}

// A Redis that does not answer cost every publish its full timeout, in the
// caller, one after another, and lost the event. A caller now spends a queue
// send on a publish, the publisher keeps the events while the server is away,
// and every one of them is delivered, in order, once it answers again. The
// outage is one log line when it begins.
func TestRedisPublishOutageDelaysEventsAndLosesNone(t *testing.T) {
	url := startRedis(t)
	admin := redisAdmin(t, url)
	bus, err := newRedisEventBus(url, "", publishTuning{
		queue: publishQueueSize, timeout: 200 * time.Millisecond, retryMin: 100 * time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(bus.Close)
	logs := captureLogs(t)

	got := make(chan platev.Event, 256)
	bus.SubscribeAll(func(ev platev.Event) { got <- ev })

	resume := pauseWrites(t, admin)
	const events = 300
	start := time.Now()
	for i := range events {
		bus.Publish(platev.Event{Type: "test.outage", Data: map[string]string{"n": strconv.Itoa(i)}})
	}
	assert.Less(t, time.Since(start), bus.publishTimeout,
		"%d publishes to a server that does not answer took %v", events, time.Since(start))

	// Several writes fail while the server is away. They are one line.
	require.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "redis-event-bus: publish error")
	}, 5*time.Second, 10*time.Millisecond)
	time.Sleep(5 * bus.publishTimeout)
	assert.Equal(t, 1, strings.Count(logs.String(), "redis-event-bus: publish error"),
		"the outage is logged once while it lasts:\n%s", logs.String())

	resume()
	// A write the server held may land as well as its retry, so an event can
	// arrive twice. Each arrives, and the first arrivals are in order.
	next := 0
	deadline := time.After(20 * time.Second)
	for next < events {
		select {
		case ev := <-got:
			n, err := strconv.Atoi(ev.Data["n"])
			require.NoError(t, err)
			require.LessOrEqual(t, n, next, "event %d arrived before event %d", n, next)
			if n == next {
				next++
			}
		case <-deadline:
			t.Fatalf("event %d of %d never arrived after the server came back", next, events)
		}
	}
	assert.NotContains(t, logs.String(), "is lost", "no event was given up")
}

var lostEventLine = regexp.MustCompile(`event was not published and is lost" event_id=(\S+) event_type=(\S+) project_id=(\S+) refs="?([^"\s]+)"?`)

// When Redis stays away for longer than the queue holds, a publish waits for
// room for one timeout and the event is then given up. Each event given up has
// a line of its own with its id, its type and the ids it names, and every
// event published is either delivered once the server is back or on such a
// line: none goes missing without a record.
func TestRedisPublishQueueOverflowLogsEachLostEvent(t *testing.T) {
	url := startRedis(t)
	admin := redisAdmin(t, url)
	bus, err := newRedisEventBus(url, "", publishTuning{
		queue: 8, timeout: 20 * time.Millisecond, retryMin: 10 * time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(bus.Close)

	var mu sync.Mutex
	delivered := map[string]bool{}
	bus.SubscribeAll(func(ev platev.Event) {
		mu.Lock()
		defer mu.Unlock()
		delivered[ev.ID] = true
	})
	logs := captureLogs(t)

	resume := pauseWrites(t, admin)
	// More than one batch and the queue hold, of two types in turn.
	types := []platev.EventType{"block.updated", "push.completed"}
	published := map[string]platev.EventType{}
	for i := range 2 * (publishBatch + 8) {
		ev := platev.Event{
			ID: fmt.Sprintf("ev-%d", i), Type: types[i%2], ProjectID: "proj-1",
			Data: map[string]string{"block_id": fmt.Sprintf("blk-%d", i), "name": "not an id"},
		}
		bus.Publish(ev)
		published[ev.ID] = ev.Type
	}
	resume()

	lost := func() map[string]platev.EventType {
		out := map[string]platev.EventType{}
		for _, m := range lostEventLine.FindAllStringSubmatch(logs.String(), -1) {
			out[m[1]] = platev.EventType(m[2])
			n := strings.TrimPrefix(m[1], "ev-")
			assert.Equal(t, "proj-1", m[3])
			assert.Equal(t, "block_id=blk-"+n, m[4], "the line names the ids the event carries, and nothing else")
		}
		return out
	}
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered)+len(lost()) == len(published)
	}, 20*time.Second, 20*time.Millisecond, "every published event is delivered or logged as lost")

	gaveUp := lost()
	lostTypes := map[platev.EventType]int{}
	for id, typ := range gaveUp {
		assert.Equal(t, published[id], typ, "event %s is logged under its own type", id)
		assert.False(t, delivered[id], "event %s was both delivered and logged as lost", id)
		lostTypes[typ]++
	}
	for _, typ := range types {
		assert.Positive(t, lostTypes[typ], "the queue overflowed, so events of type %s were given up", typ)
	}
}

// Each reader's start and end is logged with the number of readers live after
// it, so a subscription that never ends can be counted from the log. A fan-out
// subscription ends when it is unsubscribed, which is what the gRPC Subscribe
// handler does when its stream's context ends.
func TestRedisReaderLifecycleIsLoggedWithLiveCounts(t *testing.T) {
	url := startRedis(t)
	bus := newRedisBusAt(t, url)
	logs := captureLogs(t)

	group := bus.SubscribeGroup("lifecycle", func(platev.Event) error { return nil })
	a := bus.Subscribe("test.a", func(platev.Event) {})
	b := bus.SubscribeAll(func(platev.Event) {})
	require.Eventually(t, func() bool {
		return strings.Contains(logs.String(), `msg="redis-event-bus: group reader started" group=lifecycle group_readers=1`)
	}, 5*time.Second, 5*time.Millisecond, logs.String())
	assert.Contains(t, logs.String(), `msg="redis-event-bus: fanout subscriber started" subscriber_id=`+a.ID+` event_type=test.a group_readers=`)
	assert.EqualValues(t, 2, bus.fanoutSubs.Load())
	assert.EqualValues(t, 1, bus.groupReaders.Load())

	bus.Unsubscribe(a)
	assert.Contains(t, logs.String(), `msg="redis-event-bus: fanout subscriber ended" subscriber_id=`+a.ID)
	assert.EqualValues(t, 1, bus.fanoutSubs.Load())
	bus.Unsubscribe(b)
	bus.Unsubscribe(group)
	assert.Contains(t, logs.String(), `msg="redis-event-bus: group reader ended" group=lifecycle group_readers=0 fanout_subscribers=0`)
	assert.Zero(t, bus.fanoutSubs.Load())
	assert.Zero(t, bus.groupReaders.Load())
}

// Closing the bus waited for each reader's blocking read to time out, one
// reader after another, so a server with twenty consumer groups took longer to
// stop than the orchestrator allows a task. Every reader stops at once.
func TestRedisCloseDoesNotWaitOutEveryBlockingRead(t *testing.T) {
	url := startRedis(t)
	admin := redisAdmin(t, url)
	bus, err := NewRedisEventBus(url, "")
	require.NoError(t, err)

	const groups = 24
	for i := range groups {
		bus.SubscribeGroup(fmt.Sprintf("group-%d", i), func(platev.Event) error { return nil })
	}
	bus.SubscribeAll(func(platev.Event) {})
	awaitReadersBlocked(t, admin, bus, groups)

	start := time.Now()
	bus.Close()
	assert.Less(t, time.Since(start), 2*time.Second, "closing waited for the readers' block time")
	total, _ := busConns(t, admin, bus)
	assert.Zero(t, total, "a closed bus holds no connection")
}
