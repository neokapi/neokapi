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

// awaitGone waits until the server has noticed that a closed bus is gone. Until
// then the bus's blocking read stands on the server, and an event published
// meanwhile is handed to that reader: it stays with the group, and arrives only
// once the reclaim sweep takes it over.
func awaitGone(t *testing.T, admin *redis.Client, bus *RedisEventBus) {
	t.Helper()
	require.Eventually(t, func() bool {
		total, _ := busConns(t, admin, bus)
		return total == 0
	}, 20*time.Second, 20*time.Millisecond, "the server still holds connections of the closed bus")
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
	tune := defaultPublishTuning()
	tune.timeout, tune.retryMin = 200*time.Millisecond, 100*time.Millisecond
	bus, err := newRedisEventBus(url, "", tune)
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

var lostEventLine = regexp.MustCompile(`event was not published and is lost" event_id=(\S+) event_type=(\S+) project_id=(\S+) refs="?([^"\s]*)"?`)

// When Redis stays away for longer than the queue holds, the first publish to
// find the queue full waits a moment for room, and every publish after it gives
// its event up at once: an outage never costs a caller a wait per event. Each
// event given up has a line of its own with its id, its type and the ids it
// names, and every event published is either delivered once the server is back
// or on such a line. None goes missing without a record.
func TestRedisPublishQueueOverflowLogsEachLostEvent(t *testing.T) {
	url := startRedis(t)
	admin := redisAdmin(t, url)
	tune := defaultPublishTuning()
	tune.queue, tune.timeout, tune.retryMin, tune.fullWait = 8, time.Second, time.Minute, 50*time.Millisecond
	bus, err := newRedisEventBus(url, "", tune)
	require.NoError(t, err)
	t.Cleanup(bus.Close)

	// Another bus reads the stream, as another server instance would.
	reader := newRedisBusAt(t, url)
	var mu sync.Mutex
	delivered := map[string]bool{}
	reader.SubscribeAll(func(ev platev.Event) {
		mu.Lock()
		defer mu.Unlock()
		delivered[ev.ID] = true
	})
	logs := captureLogs(t)

	resume := pauseWrites(t, admin)
	// More than one batch and the queue hold, of two types in turn.
	types := []platev.EventType{"block.updated", "push.completed"}
	published := map[string]platev.EventType{}
	var slowest time.Duration
	outage := time.Now()
	for i := range 2 * (publishBatch + 8) {
		ev := platev.Event{
			ID: fmt.Sprintf("ev-%d", i), Type: types[i%2], ProjectID: "proj-1", Actor: "user-1", Source: "test",
			Data: map[string]string{"block_id": fmt.Sprintf("blk-%d", i), "name": "not an id"},
		}
		start := time.Now()
		bus.Publish(ev)
		slowest = max(slowest, time.Since(start))
		published[ev.ID] = ev.Type
	}
	// 272 publishes, most of them on a full queue, and the server away for
	// all of them: one waited for room, and the rest returned at once.
	assert.Less(t, slowest, 4*tune.fullWait, "a publish on a full queue waits at most the brief wait for room")
	assert.Less(t, time.Since(outage), 10*tune.fullWait, "the publishes of an outage do not each wait")
	// The publisher's retry is a minute away. The close makes its last write,
	// which the server takes now.
	resume()
	bus.Close()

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

	assert.Contains(t, logs.String(), `actor_id=user-1 source=test`, "the line names who did it")
	assert.NotContains(t, logs.String(), "not an id", "the line carries none of the event's data")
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

// The publisher's last writes at close share one deadline. When Redis does not
// take them within it, the close returns and each event still held is logged
// as lost: a shutdown is bounded however much is queued.
func TestRedisCloseFlushIsBoundedAndLogsWhatItCouldNotWrite(t *testing.T) {
	url := startRedis(t)
	admin := redisAdmin(t, url)
	tune := defaultPublishTuning()
	tune.timeout, tune.retryMin, tune.closeFlush = 2*time.Second, time.Minute, 300*time.Millisecond
	bus, err := newRedisEventBus(url, "", tune)
	require.NoError(t, err)
	logs := captureLogs(t)

	pauseWrites(t, admin)
	const events = 300
	for i := range events {
		bus.Publish(platev.Event{ID: fmt.Sprintf("ev-%d", i), Type: "test.close", ProjectID: "proj-1"})
	}

	start := time.Now()
	bus.Close()
	assert.Less(t, time.Since(start), tune.timeout+2*tune.closeFlush,
		"the close waits for the write in flight and then for the flush deadline, and no longer")
	lost := map[string]bool{}
	for _, m := range lostEventLine.FindAllStringSubmatch(logs.String(), -1) {
		lost[m[1]] = true
	}
	assert.Len(t, lost, events, "every event the close could not write has a line")
}

// The line about a lost event names the event and carries nothing of it: no
// content, no address, no value from its data other than an id.
func TestLostEventLineNamesTheEventAndCarriesNoContent(t *testing.T) {
	logs := captureLogs(t)
	ev := platev.Event{
		ID: "ev-1", Type: "block.updated", ProjectID: "proj-1", Actor: "user-1", Source: "store",
		IP: "203.0.113.7", UserAgent: "kapi/1.4",
		Data: map[string]string{
			"block_id": "blk-9", "text": "Quarterly results are confidential",
			"actor_name": "Ada Lovelace", "email": "ada@example.com", "claim_token": "bwt_s3cr3tvalue",
		},
		Before: map[string]string{"text": "The old wording"},
		After:  map[string]string{"text": "The new wording"},
	}
	logLostEvent(queuedEvent{
		eventType: ev.Type, id: ev.ID, project: ev.ProjectID,
		actor: actorID(ev.Actor), source: ev.Source, refs: eventRefs(ev.Data),
	}, "the publish queue is full")

	out := logs.String()
	assert.Contains(t, out, `event_id=ev-1 event_type=block.updated project_id=proj-1 refs="block_id=blk-9" actor_id=user-1 source=store`)
	for _, absent := range []string{
		"confidential", "wording", "Ada", "ada@example.com", "bwt_s3cr3tvalue", "203.0.113.7", "kapi/1.4",
	} {
		assert.NotContains(t, out, absent)
	}

	// An actor given as an address is not an id, and is left out.
	assert.Empty(t, actorID("ada@example.com"))
	assert.Empty(t, actorID("Ada Lovelace"))
}

// One subscriber that never reads does not hold the others up. They receive
// every event promptly, the stuck one costs one short wait in all and then
// loses its events, and a subscribe and an unsubscribe go through meanwhile.
func TestRedisFanoutStuckSubscriberDoesNotDelayTheOthers(t *testing.T) {
	url := startRedis(t)
	bus := newRedisBusAt(t, url)

	// The stuck subscriber takes one event and never returns from it, so its
	// buffer then fills and stays full.
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	took := make(chan struct{}, 1)
	stuck := bus.SubscribeAll(func(platev.Event) {
		select {
		case took <- struct{}{}:
		default:
		}
		<-release
	})
	var got atomic.Int64
	bus.SubscribeAll(func(platev.Event) { got.Add(1) })
	bus.Publish(platev.Event{Type: "test.stuck"})
	select {
	case <-took:
	case <-time.After(5 * time.Second):
		t.Fatal("the stuck subscriber never received its first event")
	}

	// Enough events to fill the stuck subscriber's buffer twice over. The
	// tail's waits for it are counted rather than timed, so a loaded machine
	// can neither hide a wait nor pass a slow round trip off as one.
	const events = 2*fanoutBuffer + 100
	for range events {
		bus.Publish(platev.Event{Type: "test.stuck"})
	}
	require.Eventually(t, func() bool { return got.Load() == events+1 }, 10*time.Second, 5*time.Millisecond,
		"the subscriber that reads receives every event")
	assert.EqualValues(t, 1, fanoutWaits(bus, stuck), "the stuck subscriber was waited for once, not once per event")

	// Subscribing and unsubscribing do not wait on the stuck subscriber.
	start := time.Now()
	other := bus.Subscribe("test.other", func(platev.Event) {})
	bus.Unsubscribe(other)
	assert.Less(t, time.Since(start), time.Second)

	// The events keep arriving for the one that reads.
	before := got.Load()
	bus.Publish(platev.Event{Type: "test.stuck"})
	require.Eventually(t, func() bool { return got.Load() == before+1 }, 5*time.Second, time.Millisecond)
	assert.EqualValues(t, 1, fanoutWaits(bus, stuck), "a subscriber that is behind is not waited for again")
}

// fanoutWaits is how many times the tail waited for room in sub's buffer.
func fanoutWaits(bus *RedisEventBus, sub *platev.Subscription) int64 {
	bus.fanMu.Lock()
	defer bus.fanMu.Unlock()
	return bus.fanout[sub.ID].waits.Load()
}

// streamEventIDs reads the ids of the events the stream holds.
func streamEventIDs(t *testing.T, admin *redis.Client) map[string]bool {
	t.Helper()
	msgs, err := admin.XRange(context.Background(), defaultEventStream, "-", "+").Result()
	require.NoError(t, err)
	out := map[string]bool{}
	for _, msg := range msgs {
		if ev, ok := decodeEvent(msg); ok {
			out[ev.ID] = true
		}
	}
	return out
}

// Publishers that race the close lose nothing in silence. A publish that is
// handed over before the close is written by the publisher's last writes, and
// one that comes after is refused with a line. Written and refused add up to
// what was published, and no event is both.
func TestRedisPublishRacingCloseLosesNothingInSilence(t *testing.T) {
	url := startRedis(t)
	admin := redisAdmin(t, url)
	logs := captureLogs(t)

	bus, err := NewRedisEventBus(url, "")
	require.NoError(t, err)
	const publishers, each = 16, 200
	var done sync.WaitGroup
	done.Add(publishers)
	for p := range publishers {
		go func() {
			defer done.Done()
			for i := range each {
				bus.Publish(platev.Event{ID: fmt.Sprintf("ev-%d-%d", p, i), Type: "test.race", ProjectID: "proj-1"})
			}
		}()
	}
	// The close lands while the publishers are part way through, once the
	// first event is on the stream. The blocking read returns when that write
	// lands, and the publisher gives one write publishTimeout.
	_, err = admin.XRead(context.Background(), &redis.XReadArgs{
		Streams: []string{defaultEventStream, "0"}, Count: 1, Block: bus.publishTimeout,
	}).Result()
	require.NoError(t, err, "no event reached the stream within one write's timeout; the bus logged:\n%s", logs.String())
	bus.Close()
	done.Wait()

	// Close has returned and every publisher has finished, so the stream and
	// the log are final.
	written := streamEventIDs(t, admin)
	refused := map[string]bool{}
	for _, m := range lostEventLine.FindAllStringSubmatch(logs.String(), -1) {
		refused[m[1]] = true
	}
	t.Logf("written %d, refused %d of %d", len(written), len(refused), publishers*each)
	assert.Equal(t, publishers*each, len(written)+len(refused), "every event is on the stream or refused with a line")
	for id := range refused {
		assert.False(t, written[id], "event %s was both written and refused", id)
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
	assert.Zero(t, bus.openReaders.Load(), "every reader client is closed when Close returns")
	// The bus has closed every socket when Close returns; the server notices
	// each disconnect on its own event loop, so its client list catches up a
	// moment later. A connection the bus kept open never leaves the list.
	assert.Eventually(t, func() bool {
		total, _ := busConns(t, admin, bus)
		return total == 0
	}, 5*time.Second, 10*time.Millisecond, "a closed bus holds no connection")
}
