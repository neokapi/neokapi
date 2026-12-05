package event

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// publishPaced publishes n events of type typ numbered from 0, waiting for the
// publisher whenever its queue is nearly full, so the burst measures the
// stream and not the in-process queue.
func publishPaced(t *testing.T, bus *RedisEventBus, typ platev.EventType, n int) {
	t.Helper()
	for i := range n {
		for len(bus.queue) > cap(bus.queue)/2 {
			time.Sleep(time.Millisecond)
		}
		bus.Publish(platev.Event{Type: typ, Data: map[string]string{"n": strconv.Itoa(i)}})
	}
}

// TestRedisTrimKeepsWhatASlowGroupHasNotRead publishes a burst three times the
// old 10,000-entry cap while one consumer group is stalled, with the trimmer
// running throughout. The stalled group must still receive every event once it
// resumes, and the stream must shrink once every group has read it.
func TestRedisTrimKeepsWhatASlowGroupHasNotRead(t *testing.T) {
	url := startRedis(t)
	tune := defaultPublishTuning()
	tune.trimInterval = 50 * time.Millisecond
	bus, err := newRedisEventBus(url, "", tune)
	require.NoError(t, err)
	t.Cleanup(bus.Close)

	const burst = 30_000
	const typ = platev.EventType("test.burst")

	var fastMu sync.Mutex
	fast := map[string]bool{}
	bus.SubscribeGroup("fast", func(ev platev.Event) error {
		if ev.Type == typ {
			fastMu.Lock()
			fast[ev.Data["n"]] = true
			fastMu.Unlock()
		}
		return nil
	})

	release := make(chan struct{})
	var releaseOnce sync.Once
	resume := func() { releaseOnce.Do(func() { close(release) }) }
	// A failed assertion still lets the stalled handler go, so the bus closes.
	t.Cleanup(resume)
	var slowMu sync.Mutex
	slow := map[string]bool{}
	bus.SubscribeGroup("slow", func(ev platev.Event) error {
		<-release
		if ev.Type == typ {
			slowMu.Lock()
			slow[ev.Data["n"]] = true
			slowMu.Unlock()
		}
		return nil
	})
	awaitGroup(t, bus, "fast")
	awaitGroup(t, bus, "slow")

	publishPaced(t, bus, typ, burst)
	require.Eventually(t, func() bool {
		fastMu.Lock()
		defer fastMu.Unlock()
		return len(fast) == burst
	}, time.Minute, 50*time.Millisecond, "the fast group reads the whole burst")

	// The trimmer has run every 50 ms during the burst; trim once more now
	// that the fast group is done. The slow group still holds the floor, and
	// nothing it has not read may go.
	_, err = bus.trimStream(context.Background())
	require.NoError(t, err)
	length, err := bus.client.XLen(context.Background(), defaultEventStream).Result()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, length, int64(burst-1), "entries the slow group has not read are kept")

	resume()
	require.Eventually(t, func() bool {
		slowMu.Lock()
		defer slowMu.Unlock()
		return len(slow) == burst
	}, 2*time.Minute, 100*time.Millisecond, "the slow group receives every event of the burst")
	assert.Equal(t, int64(0), pendingCount(t, bus, "slow"))

	// Every group has read and acknowledged the burst: a trim removes it.
	require.Eventually(t, func() bool {
		_, err := bus.trimStream(context.Background())
		require.NoError(t, err)
		n, err := bus.client.XLen(context.Background(), defaultEventStream).Result()
		require.NoError(t, err)
		return n < burst/10
	}, 10*time.Second, 100*time.Millisecond, "a stream every group has read is trimmed")
}

// redisStreamNodeEntries is Redis's default stream-node-max-entries. An
// approximate MAXLEN removes whole nodes only, so a capped stream can exceed
// its cap by up to one node.
const redisStreamNodeEntries = 100

// newCappedBus is a bus with a small hard cap whose trimmer never fires on its
// own, so a test trims by hand.
func newCappedBus(t *testing.T, hardCap int64) *RedisEventBus {
	t.Helper()
	tune := defaultPublishTuning()
	tune.trimInterval = time.Hour
	tune.hardCap = hardCap
	bus, err := newRedisEventBus(startRedis(t), "", tune)
	require.NoError(t, err)
	t.Cleanup(bus.Close)
	return bus
}

// awaitPublished waits until the publisher has written n events, and returns
// the stream's length then.
func awaitPublished(t *testing.T, bus *RedisEventBus, n int64) int64 {
	t.Helper()
	require.Eventually(t, func() bool { return len(bus.queue) == 0 }, 10*time.Second, 10*time.Millisecond)
	// The queue is empty once the publisher has taken the last batch; its
	// write lands within the publish timeout.
	var length int64
	require.Eventually(t, func() bool {
		info, err := bus.client.XInfoStream(context.Background(), defaultEventStream).Result()
		if err != nil {
			return false
		}
		length = info.Length
		return info.LastGeneratedID != "" && info.EntriesAdded == n
	}, 10*time.Second, 10*time.Millisecond, "the publisher writes every event")
	return length
}

// TestRedisTrimHardCapIsLoud fills the stream past the hard cap behind a group
// that never reads. Each append keeps the stream near the cap, and the trim
// drops it to the cap exactly, counts what it dropped and records the length.
func TestRedisTrimHardCapIsLoud(t *testing.T) {
	bus := newCappedBus(t, 500)

	// A group that exists and never reads: created at the head, then left.
	require.NoError(t, bus.client.XGroupCreateMkStream(context.Background(), defaultEventStream, "abandoned", "$").Err())
	publishPaced(t, bus, "test.fill", 2000)
	length := awaitPublished(t, bus, 2000)
	assert.LessOrEqual(t, length, int64(500+redisStreamNodeEntries), "each append caps the stream")

	before := testutil.ToFloat64(observe.EventStreamCapDroppedTotal)
	res, err := bus.trimStream(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(0), res.trimmed, "nothing below the abandoned group's position is read")
	assert.Equal(t, "abandoned", res.holder)
	assert.Equal(t, length-500, res.capDropped)
	assert.InDelta(t, float64(length-500), testutil.ToFloat64(observe.EventStreamCapDroppedTotal)-before, 0)
	assert.InDelta(t, 500, testutil.ToFloat64(observe.EventStreamLength), 0)
	n, err := bus.client.XLen(context.Background(), defaultEventStream).Result()
	require.NoError(t, err)
	assert.Equal(t, int64(500), n)
}

// TestRedisTrimStaysBoundedWhenTheFloorFails is the error path: the trim's
// first step fails on every call, as it would if Redis refused XINFO or
// XPENDING. The stream stays bounded by the cap each append carries, and the
// trim still enforces the cap and reports the failure.
func TestRedisTrimStaysBoundedWhenTheFloorFails(t *testing.T) {
	bus := newCappedBus(t, 500)
	floorDown := errors.New("XINFO GROUPS refused")
	// Set before any trim runs: the trimmer's first tick is an hour away.
	bus.trimFloor = func(context.Context) (trimResult, error) { return trimResult{}, floorDown }

	require.NoError(t, bus.client.XGroupCreateMkStream(context.Background(), defaultEventStream, "abandoned", "$").Err())
	publishPaced(t, bus, "test.fill", 2000)
	length := awaitPublished(t, bus, 2000)
	assert.LessOrEqual(t, length, int64(500+redisStreamNodeEntries), "the stream is bounded with no trim at all")

	res, err := bus.trimStream(context.Background())
	require.ErrorIs(t, err, floorDown, "the failed step is reported")
	assert.Equal(t, int64(500), res.length, "the cap is enforced although the floor could not be read")
	n, err := bus.client.XLen(context.Background(), defaultEventStream).Result()
	require.NoError(t, err)
	assert.Equal(t, int64(500), n)
}

func TestCompareStreamIDs(t *testing.T) {
	assert.Equal(t, -1, compareStreamIDs("1-0", "2-0"))
	assert.Equal(t, -1, compareStreamIDs("10-5", "10-12"), "sequence numbers compare as numbers")
	assert.Equal(t, 1, compareStreamIDs("100-0", "99-9"), "milliseconds compare as numbers")
	assert.Equal(t, 0, compareStreamIDs("7-3", "7-3"))
	assert.Equal(t, -1, compareStreamIDs("garbage", "0-0"), "an id that does not parse sorts first")
}
