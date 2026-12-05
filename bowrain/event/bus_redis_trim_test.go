package event

import (
	"context"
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

// TestRedisTrimHardCapIsLoud fills the stream past the hard cap behind a group
// that never reads. The trim drops down to the cap and counts what it dropped.
func TestRedisTrimHardCapIsLoud(t *testing.T) {
	url := startRedis(t)
	tune := defaultPublishTuning()
	tune.trimInterval = time.Hour // the test trims by hand
	bus, err := newRedisEventBus(url, "", tune)
	require.NoError(t, err)
	t.Cleanup(bus.Close)
	bus.hardCap = 500

	// A group that exists and never reads: created at the head, then left.
	require.NoError(t, bus.client.XGroupCreateMkStream(context.Background(), defaultEventStream, "abandoned", "$").Err())
	publishPaced(t, bus, "test.fill", 2000)
	require.Eventually(t, func() bool {
		n, _ := bus.client.XLen(context.Background(), defaultEventStream).Result()
		return n == 2000
	}, 10*time.Second, 20*time.Millisecond)

	before := testutil.ToFloat64(observe.EventStreamCapDroppedTotal)
	res, err := bus.trimStream(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(0), res.trimmed, "nothing below the abandoned group's position is read")
	assert.Equal(t, int64(1500), res.capDropped)
	assert.InDelta(t, 1500, testutil.ToFloat64(observe.EventStreamCapDroppedTotal)-before, 0)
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
