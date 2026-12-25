package event

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/testutil/testimage"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// startRedis returns the URL of a Redis with nothing in it. Exercises real
// Redis Streams (XADD/XREAD/XREADGROUP), the same code path as ElastiCache in
// production, per the no-mocks rule.
//
// Every test in the package shares one server, started by the first test that
// asks and stopped by TestMain, and each test empties it first. The tests here
// do not run in parallel, so emptying the server isolates them as a container
// each did. One start per package is one request to the container runtime,
// where a container per test made two dozen, each a chance for a loaded
// machine to miss the startup deadline.
//
// An already-running Redis opts in through BOWRAIN_TEST_REDIS_URL, the way
// pgtest's BOWRAIN_TEST_POSTGRES_URL does, so these run on a machine with no
// container runtime.
func startRedis(t *testing.T) string {
	t.Helper()
	url := os.Getenv("BOWRAIN_TEST_REDIS_URL")
	if url == "" {
		if testing.Short() {
			t.Skip("skipping Redis container test in -short mode")
		}
		sharedRedis.once.Do(startSharedRedis)
		require.NoError(t, sharedRedis.err, "start the package's Redis container")
		url = sharedRedis.url
	}
	opts, err := redis.ParseURL(url)
	require.NoError(t, err)
	client := redis.NewClient(opts)
	defer func() { _ = client.Close() }()
	require.NoError(t, client.FlushAll(context.Background()).Err())
	return url
}

// sharedRedis is the package's one Redis container.
var sharedRedis struct {
	once      sync.Once
	container testcontainers.Container
	url       string
	err       error
}

// startSharedRedis starts the package's Redis container. A start that fails
// says why: what the runtime answered, how long it took, and the container's
// state and log.
func startSharedRedis() {
	ctx := context.Background()
	begun := time.Now()
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		Image:        testimage.Redis,
		ExposedPorts: []string{"6379/tcp"},
		// The server logs that it is ready before the runtime may forward the
		// mapped port, so the wait also needs a connection through that port
		// to be answered.
		WaitingFor: wait.ForAll(
			wait.ForLog("Ready to accept connections"),
			wait.ForListeningPort("6379/tcp"),
		).WithDeadline(time.Minute),
		Started: true,
	})
	sharedRedis.container = container
	if err != nil {
		sharedRedis.err = fmt.Errorf("after %s: %w%s", time.Since(begun).Round(time.Millisecond), err, containerReport(container))
		return
	}
	host, err := container.Host(ctx)
	if err != nil {
		sharedRedis.err = err
		return
	}
	port, err := container.MappedPort(ctx, "6379/tcp")
	if err != nil {
		sharedRedis.err = err
		return
	}
	sharedRedis.url = "redis://" + host + ":" + port.Port()
}

// containerReport is the state and log of a container that did not start.
func containerReport(c testcontainers.Container) string {
	if c == nil {
		return " (no container was created)"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out strings.Builder
	if st, err := c.State(ctx); err == nil {
		fmt.Fprintf(&out, "\ncontainer state: %s, exit code %d, error %q", st.Status, st.ExitCode, st.Error)
	}
	if r, err := c.Logs(ctx); err == nil {
		logs, _ := io.ReadAll(r)
		_ = r.Close()
		fmt.Fprintf(&out, "\ncontainer log:\n%s", logs)
	}
	return out.String()
}

// stopSharedRedis stops the package's Redis container, if a test started it.
func stopSharedRedis() {
	if sharedRedis.container != nil {
		_ = sharedRedis.container.Terminate(context.Background())
	}
}

// newRedisBus starts a throwaway Redis and returns an event bus on it.
func newRedisBus(t *testing.T) *RedisEventBus {
	t.Helper()
	return newRedisBusAt(t, startRedis(t))
}

// newRedisBusAt returns a bus on an already-running Redis, so a test can model
// separate server instances (distinct consumer IDs) sharing one stream.
func newRedisBusAt(t *testing.T, url string) *RedisEventBus {
	t.Helper()
	bus, err := NewRedisEventBus(url, "")
	require.NoError(t, err)
	t.Cleanup(bus.Close)
	return bus
}

func waitEvent(t *testing.T, ch <-chan platev.Event, timeout time.Duration) platev.Event {
	t.Helper()
	select {
	case ev := <-ch:
		return ev
	case <-time.After(timeout):
		t.Fatal("timed out waiting for event")
		return platev.Event{}
	}
}

// SubscribeAll delivers every published event.
func TestRedisFanoutDelivers(t *testing.T) {
	bus := newRedisBus(t)
	got := make(chan platev.Event, 4)
	bus.SubscribeAll(func(ev platev.Event) { got <- ev })

	bus.Publish(platev.Event{Type: "test.a"})
	ev := waitEvent(t, got, 5*time.Second)
	assert.Equal(t, platev.EventType("test.a"), ev.Type)
	assert.NotEmpty(t, ev.ID, "Publish must stamp an ID")
}

// Subscribe(type) filters to that type; other types never reach the handler.
func TestRedisTypeFilter(t *testing.T) {
	bus := newRedisBus(t)
	got := make(chan platev.Event, 4)
	bus.Subscribe("test.a", func(ev platev.Event) { got <- ev })

	bus.Publish(platev.Event{Type: "test.b"})
	bus.Publish(platev.Event{Type: "test.a"})

	ev := waitEvent(t, got, 5*time.Second)
	assert.Equal(t, platev.EventType("test.a"), ev.Type)

	select {
	case extra := <-got:
		t.Fatalf("received an event of a filtered-out type: %s", extra.Type)
	case <-time.After(500 * time.Millisecond):
	}
}

// Two independent fan-out subscribers each receive every event. This is the
// SSE-relay semantics, distinct from a consumer group.
func TestRedisTwoFanoutSubscribersBothReceive(t *testing.T) {
	bus := newRedisBus(t)
	a := make(chan platev.Event, 2)
	b := make(chan platev.Event, 2)
	bus.SubscribeAll(func(ev platev.Event) { a <- ev })
	bus.SubscribeAll(func(ev platev.Event) { b <- ev })

	bus.Publish(platev.Event{Type: "test.a"})
	assert.Equal(t, platev.EventType("test.a"), waitEvent(t, a, 5*time.Second).Type)
	assert.Equal(t, platev.EventType("test.a"), waitEvent(t, b, 5*time.Second).Type)
}

// A consumer group receives every event published after it joins, in order,
// via XREADGROUP.
func TestRedisGroupDelivers(t *testing.T) {
	bus := newRedisBus(t)
	got := make(chan platev.Event, 8)
	bus.SubscribeGroup("recorder", func(ev platev.Event) error { got <- ev; return nil })

	for range 3 {
		bus.Publish(platev.Event{Type: "test.g"})
	}
	for i := range 3 {
		ev := waitEvent(t, got, 5*time.Second)
		assert.Equal(t, platev.EventType("test.g"), ev.Type, "event %d", i)
	}
}

// The deploy-rollover scenario that motivated the durable on-push trigger: an
// event published while NO consumer of the group is up (old instance gone, new
// one not yet subscribed) is delivered once any instance rejoins the group,
// the group's acknowledged position survives subscriber downtime. Modeled with
// two separate bus instances (distinct consumer IDs) on one Redis, like two
// server generations sharing the stream, plus a publisher standing in for
// whatever emits the event mid-rollover.
func TestRedisGroupResumesAfterDowntime(t *testing.T) {
	url := startRedis(t)
	publisher := newRedisBusAt(t, url)

	// Generation 1 joins the group, handles one event, then goes away entirely
	// (deploy rollover: the old process exits).
	gen1 := newRedisBusAt(t, url)
	got1 := make(chan platev.Event, 8)
	gen1.SubscribeGroup("rollover", func(ev platev.Event) error { got1 <- ev; return nil })
	publisher.Publish(platev.Event{Type: "test.before"})
	assert.Equal(t, platev.EventType("test.before"), waitEvent(t, got1, 5*time.Second).Type)
	gen1.Close()
	awaitGone(t, redisAdmin(t, url), gen1)

	// Published during the downtime window: the event a plain Subscribe tail
	// would lose forever.
	publisher.Publish(platev.Event{Type: "test.during"})

	// Generation 2 rejoins the same group: the missed event is delivered, and
	// the already-acknowledged one is NOT redelivered.
	gen2 := newRedisBusAt(t, url)
	got2 := make(chan platev.Event, 8)
	gen2.SubscribeGroup("rollover", func(ev platev.Event) error { got2 <- ev; return nil })
	ev := waitEvent(t, got2, 5*time.Second)
	assert.Equal(t, platev.EventType("test.during"), ev.Type,
		"the event published during subscriber downtime must be delivered on rejoin")

	select {
	case extra := <-got2:
		t.Fatalf("acknowledged event redelivered: %s", extra.Type)
	case <-time.After(500 * time.Millisecond):
	}
}

// A fan-out Subscribe tails from the CURRENT stream position, so an event
// published before the subscriber (re)attaches never reaches it. That is why a
// consumer that advances state uses SubscribeGroup. Fan-out is correct for the
// SSE/gRPC relays, and this test holds it there.
func TestRedisFanoutMissesEventsBeforeSubscribe(t *testing.T) {
	url := startRedis(t)
	publisher := newRedisBusAt(t, url)

	publisher.Publish(platev.Event{Type: "test.before"})
	// Give the XADD time to land so the subscriber's head resolution follows it.
	time.Sleep(200 * time.Millisecond)

	sub := newRedisBusAt(t, url)
	got := make(chan platev.Event, 8)
	sub.SubscribeAll(func(ev platev.Event) { got <- ev })

	publisher.Publish(platev.Event{Type: "test.after"})
	assert.Equal(t, platev.EventType("test.after"), waitEvent(t, got, 5*time.Second).Type,
		"a fan-out subscriber sees only events published after it attached")

	select {
	case extra := <-got:
		t.Fatalf("fan-out unexpectedly delivered a pre-subscription event: %s", extra.Type)
	case <-time.After(500 * time.Millisecond):
	}
}

// newReclaimBusAt returns a bus whose PEL-reclaim sweep runs on a short
// interval/threshold so a test can observe a reclaim within seconds. The
// fields are set before any SubscribeGroup starts a sweep goroutine.
func newReclaimBusAt(t *testing.T, url string, interval, minIdle time.Duration) *RedisEventBus {
	t.Helper()
	bus := newRedisBusAt(t, url)
	bus.reclaimInterval = interval
	bus.reclaimMinIdle = minIdle
	return bus
}

// syncBuffer is a goroutine-safe bytes.Buffer for capturing slog output
// written from the bus's background goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The crashed-consumer scenario the XAUTOCLAIM sweep exists for: consumer A
// reads an event via XREADGROUP but dies before acknowledging it, stranding
// the entry in A's pending-entries list, invisible to every other consumer's
// ">" read. Consumer B (same group, new per-process consumer ID) must reclaim
// and handle the stranded event exactly once, must NOT re-dispatch the event A
// already acked, must WARN about the reclaim, and should prune A's leftover
// consumer identity once its PEL is empty.
func TestRedisGroupReclaimsStrandedPendingAfterCrash(t *testing.T) {
	url := startRedis(t)
	publisher := newRedisBusAt(t, url)

	// Capture the bus's slog output to assert the reclaim WARN.
	var logs syncBuffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)

	// Consumer A: a raw XREADGROUP client, modeling the process that dies
	// mid-handler. It reads both events, acks the first, and goes away with
	// the second still pending.
	ctx := context.Background()
	opts, err := redis.ParseURL(url)
	require.NoError(t, err)
	dead := redis.NewClient(opts)
	t.Cleanup(func() { _ = dead.Close() })
	require.NoError(t, dead.XGroupCreateMkStream(ctx, defaultEventStream, "crash", "$").Err())

	publisher.Publish(platev.Event{Type: "test.acked"})
	publisher.Publish(platev.Event{Type: "test.stranded"})
	// Publish queues: the read below wants both events on the stream.
	require.Eventually(t, func() bool {
		n, err := dead.XLen(ctx, defaultEventStream).Result()
		return err == nil && n == 2
	}, 5*time.Second, 5*time.Millisecond, "both events must reach the stream")

	res, err := dead.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group:    "crash",
		Consumer: "dead-consumer",
		Streams:  []string{defaultEventStream, ">"},
		Count:    10,
		Block:    5 * time.Second,
	}).Result()
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Len(t, res[0].Messages, 2, "consumer A must have both events delivered before crashing")
	require.NoError(t, dead.XAck(ctx, defaultEventStream, "crash", res[0].Messages[0].ID).Err())
	require.NoError(t, dead.Close()) // the crash: test.stranded stays delivered-but-unacked

	// Consumer B: same group, fresh consumer ID, short reclaim settings.
	sweeper := newReclaimBusAt(t, url, 150*time.Millisecond, 250*time.Millisecond)
	got := make(chan platev.Event, 8)
	sweeper.SubscribeGroup("crash", func(ev platev.Event) error { got <- ev; return nil })

	ev := waitEvent(t, got, 10*time.Second)
	assert.Equal(t, platev.EventType("test.stranded"), ev.Type,
		"the un-acked event must be reclaimed from the dead consumer's PEL")

	// Exactly once: several further sweep intervals pass without the reclaimed
	// event being redelivered, and the already-acked event never reappears.
	select {
	case extra := <-got:
		t.Fatalf("event redelivered after reclaim: %s", extra.Type)
	case <-time.After(time.Second):
	}

	assert.Contains(t, logs.String(), "reclaimed stranded pending entries",
		"the sweep must WARN when it reclaims from a dead consumer")
	assert.Contains(t, logs.String(), "group=crash")

	// Dead-consumer hygiene: once its PEL is empty and it has been idle past
	// the threshold, the sweep deletes the leftover consumer identity.
	require.Eventually(t, func() bool {
		consumers, err := publisher.client.XInfoConsumers(ctx, defaultEventStream, "crash").Result()
		if err != nil {
			return false
		}
		for _, c := range consumers {
			if c.Name == "dead-consumer" {
				return false
			}
		}
		return true
	}, 5*time.Second, 100*time.Millisecond, "dead consumer must be pruned once nothing is pending")
}
