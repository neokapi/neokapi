package event

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/core/id"
	"github.com/redis/go-redis/v9"
)

// RedisEventBus implements EventBus on a single Redis stream. It is the AWS
// production backend (Redis = ElastiCache) and reuses the Redis dependency the
// server already runs for sessions, the sync-hash cache, and agent pub/sub, so
// no separate broker is needed.
//
// Two delivery modes map onto the two subscription shapes:
//
//   - SubscribeGroup → a Redis Streams consumer group (XREADGROUP): one
//     instance in the group handles each event, and the group's position
//     survives restarts, as the durable domain-event consumers need. An
//     XAUTOCLAIM sweep reclaims entries a crashed consumer left unacknowledged,
//     so no event is lost to a process dying mid-handler.
//   - Subscribe / SubscribeAll → a tail read (XREAD from the current stream
//     head): every such subscriber sees every event, correct fan-out for the
//     SSE/gRPC relays, even across instances. One tail reader feeds every
//     fan-out subscription of the process (bus_redis_fanout.go).
//
// Publish queues an XADD for the bus's one publisher (bus_redis_publish.go),
// and a trimmer keeps the stream bounded (bus_redis_trim.go).
type RedisEventBus struct {
	// Connections. A blocking read holds its connection for the whole block
	// time, so each consumer group, the fan-out tail and the publisher own one
	// connection each. The commands that return at once (acknowledge, reclaim,
	// group administration) share the command pool. A process holds at most
	// commandPoolSize + groups + 2 connections, and no reader or command can
	// keep a publish waiting.

	// client is the command pool.
	client *redis.Client
	// connOptions builds the options of a client that holds one connection,
	// named with the given prefix.
	connOptions func(namePrefix string) *redis.Options
	stream      string
	consumerID  string

	// publishTimeout bounds one write to the stream. publishRetryMin is the
	// first pause after a failed write, publishFullWait the wait for room in a
	// full queue, and closeFlush the time the last writes get at close. All
	// are fixed when the bus is built.
	publishTimeout  time.Duration
	publishRetryMin time.Duration
	publishFullWait time.Duration
	closeFlush      time.Duration
	// queueStuck is set by the publish that waited for room in vain, and
	// cleared by the next write that succeeds.
	queueStuck atomic.Bool
	// queue holds the events waiting for the publisher. pubStop tells the
	// publisher to write what is left and stop, and pubDone says it has.
	queue   chan queuedEvent
	pubStop chan struct{}
	pubDone chan struct{}
	// pubGate orders publishes against the close: a publish holds it shared
	// while it queues its event, and Close takes it to set pubClosed.
	pubGate   sync.RWMutex
	pubClosed bool
	// reports keeps a failure that repeats to one log line per interval.
	reports *failureReport
	// How many group readers and fan-out subscriptions are live. Each start
	// and end is logged with both, so a subscription that never ends shows.
	groupReaders atomic.Int64
	fanoutSubs   atomic.Int64
	// openReaders counts reader clients not yet closed.
	openReaders atomic.Int64

	// PEL reclaim tuning; production values by default, shortened in tests.
	reclaimInterval time.Duration
	reclaimMinIdle  time.Duration

	// The trimmer (bus_redis_trim.go): hardCap is the length past which
	// entries are dropped even below a group's position (each append caps the
	// stream there too), trimFloor is the trim's first step, stopTrim ends
	// the trimmer, and trimDone closes once it has ended. All are fixed before
	// the publisher and the trimmer start.
	hardCap   int64
	trimFloor func(context.Context) (trimResult, error)
	stopTrim  context.CancelFunc
	trimDone  chan struct{}

	mu     sync.Mutex
	subs   map[string]*redisEventSub
	tail   *redisEventSub // the fan-out tail reader, started by the first fan-out subscription
	closed bool

	fanMu  sync.Mutex
	fanout map[string]*fanoutSub

	// Entries this process is handling right now, keyed "group\x00id". The
	// reclaim sweep claims to the SAME consumer as the read loop, so without
	// this a handler slower than the min-idle threshold has its own entry
	// claimed out from under it and dispatched a second time, in-process,
	// concurrently with the first.
	inflightMu sync.Mutex
	inflight   map[[2]string]struct{}
}

type redisEventSub struct {
	cancel context.CancelFunc
	done   chan struct{}
}

const (
	defaultEventStream = "bowrain:events"
	// eventStreamMaxLen is the history kept when no consumer group reads
	// the stream (bus_redis_trim.go).
	eventStreamMaxLen = 10000
	eventReadBlock    = 5 * time.Second

	// commandPoolSize is the ceiling of the command pool. Its commands each
	// take one round trip, so a small pool serves many callers.
	commandPoolSize = 16

	// The connection names of a bus, each followed by its consumer id.
	commandClientPrefix   = "bowrain-events-cmd-"
	readerClientPrefix    = "bowrain-events-read-"
	publisherClientPrefix = "bowrain-events-pub-"

	defaultPublishTimeout = 5 * time.Second

	// failureReportInterval is how often a failure that keeps repeating is
	// logged.
	failureReportInterval = time.Minute

	// PEL reclaim: how often each group consumer sweeps for stranded pending
	// entries, and how long an entry must sit unacknowledged before it is
	// considered stranded. The min-idle threshold sits comfortably beyond any
	// synchronous handler duration, so a live consumer mid-dispatch is never
	// raced; anything older belongs to a consumer that died before acking.
	defaultReclaimInterval = 30 * time.Second
	defaultReclaimMinIdle  = time.Minute

	// reclaimBatch bounds one XAUTOCLAIM call; reclaimSweepMax bounds one
	// sweep (the next tick resumes, the PEL is capped by the stream's hard cap
	// anyway, so a sweep can never be unbounded for long).
	reclaimBatch    = 64
	reclaimSweepMax = 1024
)

// NewRedisEventBus connects to Redis and verifies the connection.
func NewRedisEventBus(redisURL, password string) (*RedisEventBus, error) {
	return newRedisEventBus(redisURL, password, defaultPublishTuning())
}

// publishTuning is what a test shortens: the publish queue's size, the
// timeout of one write, the first pause after a failed one, the wait for room
// in a full queue, and the time the last writes get at close.
type publishTuning struct {
	queue      int
	timeout    time.Duration
	retryMin   time.Duration
	fullWait   time.Duration
	closeFlush time.Duration
	// trimInterval is how often the bus trims the stream.
	trimInterval time.Duration
	// hardCap is the stream length past which entries are dropped.
	hardCap int64
}

func defaultPublishTuning() publishTuning {
	return publishTuning{
		queue: publishQueueSize, timeout: defaultPublishTimeout, retryMin: publishRetryMin,
		fullWait: publishFullWait, closeFlush: closeFlushTimeout,
		trimInterval: defaultTrimInterval, hardCap: eventStreamHardCap,
	}
}

// newRedisEventBus is NewRedisEventBus with the publisher's settings given.
// They are fixed before the publisher starts.
func newRedisEventBus(redisURL, password string, tune publishTuning) (*RedisEventBus, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("redis event bus: parse url: %w", err)
	}
	if password != "" {
		opts.Password = password
	}
	// Each connection carries a name that says which bus holds it and what
	// for, so CLIENT LIST on the server accounts for every one.
	consumerID := id.New()
	// A reader and the publisher each own one connection that nothing else
	// borrows. The URL parsed above, so it parses here.
	connOptions := func(namePrefix string) *redis.Options {
		co, _ := redis.ParseURL(redisURL)
		if password != "" {
			co.Password = password
		}
		co.PoolSize, co.MaxActiveConns, co.MinIdleConns = 1, 1, 0
		co.ContextTimeoutEnabled = true
		co.ClientName = namePrefix + consumerID
		return co
	}
	// The ceiling is set on the pool: the URL's pool_size when it names one,
	// commandPoolSize otherwise, and never a multiple of the CPU count.
	if opts.PoolSize <= 0 {
		opts.PoolSize = commandPoolSize
	}
	opts.MaxActiveConns = opts.PoolSize
	// A command's context deadline bounds its wait for the reply as well as
	// its wait for a connection.
	opts.ContextTimeoutEnabled = true
	opts.ClientName = commandClientPrefix + consumerID

	client := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis event bus: ping: %w", err)
	}
	b := &RedisEventBus{
		client:          client,
		connOptions:     connOptions,
		stream:          defaultEventStream,
		consumerID:      consumerID,
		publishTimeout:  tune.timeout,
		publishRetryMin: tune.retryMin,
		publishFullWait: tune.fullWait,
		closeFlush:      tune.closeFlush,
		queue:           make(chan queuedEvent, tune.queue),
		pubStop:         make(chan struct{}),
		pubDone:         make(chan struct{}),
		reports:         newFailureReport(failureReportInterval),
		reclaimInterval: defaultReclaimInterval,
		reclaimMinIdle:  defaultReclaimMinIdle,
		subs:            make(map[string]*redisEventSub),
		fanout:          make(map[string]*fanoutSub),
		inflight:        make(map[[2]string]struct{}),
		hardCap:         tune.hardCap,
		trimDone:        make(chan struct{}),
	}
	b.trimFloor = b.trimBelowFloor
	go b.runPublisher()
	trimCtx, stopTrim := context.WithCancel(context.Background())
	b.stopTrim = stopTrim
	go b.runTrimmer(trimCtx, tune.trimInterval)
	return b, nil
}

// newReader opens a client that holds the one connection of a blocking
// reader, and closes it when ctx ends. Closing the connection is what ends a
// read that is blocked on the server, so a reader stops at once and a shutdown
// does not wait out the block time of every group in turn.
//
// The close that ctx starts runs on a goroutine of its own, so a reader also
// calls closeReader before it reports itself done: Close returns with no
// reader connection open. closeReader closes the client once, however often
// it is called.
func (b *RedisEventBus) newReader(ctx context.Context) (reader *redis.Client, closeReader func()) {
	reader = redis.NewClient(b.connOptions(readerClientPrefix))
	b.openReaders.Add(1)
	closeReader = sync.OnceFunc(func() {
		_ = reader.Close()
		b.openReaders.Add(-1)
	})
	context.AfterFunc(ctx, closeReader)
	return reader, closeReader
}

// logReaders logs one start or end of a reader with the live counts after it.
func (b *RedisEventBus) logReaders(msg string, groups, fanouts int64, attrs ...any) {
	slog.Info(msg, append(attrs, "group_readers", groups, "fanout_subscribers", fanouts)...)
}

// claimInflight marks one entry as being handled here, reporting false when it
// already is. The release func clears it.
func (b *RedisEventBus) claimInflight(group, msgID string) (release func(), ok bool) {
	key := [2]string{group, msgID}
	b.inflightMu.Lock()
	defer b.inflightMu.Unlock()
	if _, busy := b.inflight[key]; busy {
		return nil, false
	}
	b.inflight[key] = struct{}{}
	return func() {
		b.inflightMu.Lock()
		delete(b.inflight, key)
		b.inflightMu.Unlock()
	}, true
}

// Subscribe delivers only events of the given type (fan-out).
func (b *RedisEventBus) Subscribe(eventType platev.EventType, handler platev.EventHandler) *platev.Subscription {
	return b.addFanout(eventType, handler)
}

// SubscribeAll delivers every event (fan-out).
func (b *RedisEventBus) SubscribeAll(handler platev.EventHandler) *platev.Subscription {
	return b.addFanout("", handler)
}

// SubscribeGroup joins a Redis Streams consumer group: one member of the group
// handles each event (competing consumers), and the group resumes from its last
// acknowledged position after a restart.
func (b *RedisEventBus) SubscribeGroup(group string, handler platev.GroupHandler) *platev.Subscription {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	sub := &platev.Subscription{ID: id.New(), Group: group}

	// Create the group at the current head (idempotent). BUSYGROUP means it
	// already exists, keep its persisted position rather than resetting it.
	createCtx, cancelCreate := context.WithTimeout(context.Background(), b.publishTimeout)
	err := b.client.XGroupCreateMkStream(createCtx, b.stream, group, "$").Err()
	cancelCreate()
	if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		slog.Warn("redis-event-bus: create group error", "group", group, "error", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	rs := &redisEventSub{cancel: cancel, done: make(chan struct{})}
	b.subs[sub.ID] = rs
	go b.runGroup(ctx, rs, group, handler)
	return sub
}

func (b *RedisEventBus) runGroup(ctx context.Context, rs *redisEventSub, group string, handler platev.GroupHandler) {
	defer close(rs.done)
	b.logReaders("redis-event-bus: group reader started", b.groupReaders.Add(1), b.fanoutSubs.Load(), "group", group)
	defer func() {
		b.logReaders("redis-event-bus: group reader ended", b.groupReaders.Add(-1), b.fanoutSubs.Load(), "group", group)
	}()
	// The group's blocking read holds this connection and no other.
	reader, closeReader := b.newReader(ctx)
	defer closeReader()

	// Companion PEL-reclaim sweep: XREADGROUP with ">" only ever sees
	// never-delivered entries, so an event another consumer read but died
	// before acking would otherwise sit in that dead consumer's PEL forever.
	// The sweep shares this subscription's lifetime; done closes only after
	// both goroutines return, keeping shutdown (and goleak) clean.
	reclaimDone := make(chan struct{})
	go func() {
		defer close(reclaimDone)
		b.runGroupReclaim(ctx, group, handler)
	}()
	defer func() { <-reclaimDone }()

	for {
		if ctx.Err() != nil {
			return
		}
		res, err := reader.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    group,
			Consumer: b.consumerID,
			Streams:  []string{b.stream, ">"},
			Count:    64,
			Block:    eventReadBlock,
		}).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				b.reports.cleared("read:"+group, "redis-event-bus: group read error", "group", group)
				continue
			}
			if ctx.Err() != nil {
				return
			}
			b.reports.failed("read:"+group, "redis-event-bus: group read error", err, "group", group)
			sleepCtx(ctx, time.Second)
			continue
		}
		b.reports.cleared("read:"+group, "redis-event-bus: group read error", "group", group)
		for _, st := range res {
			for _, msg := range st.Messages {
				b.handleGroupMessage(ctx, group, handler, msg, false)
			}
		}
	}
}

// handleGroupMessage decodes, dispatches, and acknowledges one group-delivered
// entry, the shared path for fresh XREADGROUP reads and XAUTOCLAIM reclaims.
//
// The ack is the handler's verdict. An entry whose handler failed stays in this
// consumer's pending list, where the reclaim sweep finds it once the consumer
// has been idle past the threshold, so a database blip during an audit append
// costs a delay rather than the record. A malformed entry is the exception: it
// will never decode, so acking it is the only way it stops arriving.
//
// reclaimed marks an entry the sweep claimed rather than one the read loop
// delivered, which is the difference between "pending when the server answered"
// and "pending now": see stillPending.
func (b *RedisEventBus) handleGroupMessage(ctx context.Context, group string, handler platev.GroupHandler, msg redis.XMessage, reclaimed bool) {
	release, free := b.claimInflight(group, msg.ID)
	if !free {
		return // this process is already handling it
	}
	defer release()

	if reclaimed && !b.stillPending(ctx, group, msg.ID) {
		return
	}

	ev, ok := decodeEvent(msg)
	if ok {
		if err := dispatchEvent(ctx, handler, ev); err != nil {
			slog.Warn("redis-event-bus: group handler failed; entry stays pending for redelivery",
				"group", group, "id", msg.ID, "event_type", ev.Type, "error", err)
			return
		}
	}
	b.ack(ctx, group, msg.ID)
}

// ack acknowledges one entry, detached from ctx so a shutdown mid-batch still
// acknowledges, and bounded so it cannot wait for good. An entry whose
// acknowledgement fails stays pending and is delivered again, so a handler
// runs twice for an event it had finished. The failure is reported.
func (b *RedisEventBus) ack(ctx context.Context, group, msgID string) {
	const msg = "redis-event-bus: acknowledge error; the entry will be delivered again"
	ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), b.publishTimeout)
	defer cancel()
	if err := b.client.XAck(ackCtx, b.stream, group, msgID).Err(); err != nil {
		b.reports.failed("ack:"+group, msg, err, "group", group)
		return
	}
	b.reports.cleared("ack:"+group, msg, "group", group)
}

// stillPending reports whether an entry the sweep claimed is pending now.
//
// XAUTOCLAIM answers for the moment the server ran it. A handler that finished
// between that moment and this one acknowledged the entry, and dispatching it
// would run a second copy of work that already succeeded: a second inbox row
// and a second email from a batch that had merely taken its time. The claim the
// caller holds is what makes the answer keep: with it taken, no acknowledgement
// from this process can be outstanding for the entry, because a handler
// acknowledges before it releases.
//
// An error is unknowable rather than false, so the entry is dispatched. That is
// the at-least-once side of the trade the sweep already makes.
func (b *RedisEventBus) stillPending(ctx context.Context, group, msgID string) bool {
	pend, err := b.client.XPendingExt(ctx, &redis.XPendingExtArgs{
		Stream: b.stream,
		Group:  group,
		Start:  msgID,
		End:    msgID,
		Count:  1,
	}).Result()
	if err != nil {
		if ctx.Err() == nil {
			b.reports.failed("pending:"+group, "redis-event-bus: pending check error", err, "group", group)
		}
		return true
	}
	return len(pend) > 0
}

// runGroupReclaim periodically sweeps the group's pending-entries list for
// entries stranded by a crashed consumer and redispatches them here.
func (b *RedisEventBus) runGroupReclaim(ctx context.Context, group string, handler platev.GroupHandler) {
	ticker := time.NewTicker(b.reclaimInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		_ = observe.Contain(ctx, "event reclaim", func() error {
			b.reclaimStranded(ctx, group, handler)
			b.pruneDeadConsumers(ctx, group)
			return nil
		})
	}
}

// reclaimStranded runs XAUTOCLAIM over the group's PEL, claiming entries idle
// beyond the min-idle threshold to this consumer and dispatching them through
// the normal handler + ack path.
//
// It claims to the same consumer as the read loop, so it claims entries this
// process is still working on: in the PEL a slow handler looks like a dead
// one. The in-flight set keeps that from becoming a second concurrent
// dispatch.

// A reclaimed entry can reach a handler that already ran it, since its first
// consumer could have died between the side effect and the XACK. Every group
// handler is keyed on something the event carries (the event id, or the run it
// would start), so a second pass does nothing.

// poisonDeliveryCap is how many deliveries a pending entry gets before the
// reclaim sweep gives up and acks it away. Failing entries redelivered without
// bound once ground the server through 70k+ retries per half hour.
const poisonDeliveryCap = 10

func (b *RedisEventBus) reclaimStranded(ctx context.Context, group string, handler platev.GroupHandler) {
	start := "0-0"
	claimed := 0
	for claimed < reclaimSweepMax {
		msgs, next, err := b.client.XAutoClaim(ctx, &redis.XAutoClaimArgs{
			Stream:   b.stream,
			Group:    group,
			Consumer: b.consumerID,
			MinIdle:  b.reclaimMinIdle,
			Start:    start,
			Count:    reclaimBatch,
		}).Result()
		if err != nil {
			if ctx.Err() == nil {
				b.reports.failed("reclaim:"+group, "redis-event-bus: reclaim error", err, "group", group)
			}
			break
		}
		// A handler that fails the same entry forever must not hold the
		// group's sweep hostage: past the delivery cap the entry is acked
		// away loudly. The cap is generous, real transients (a database
		// blip, a deploy) resolve in a couple of deliveries.
		retries := map[string]int64{}
		if len(msgs) > 0 {
			if pend, perr := b.client.XPendingExt(ctx, &redis.XPendingExtArgs{
				Stream: b.stream,
				Group:  group,
				Start:  msgs[0].ID,
				End:    msgs[len(msgs)-1].ID,
				Count:  int64(len(msgs)),
			}).Result(); perr == nil {
				for _, pe := range pend {
					retries[pe.ID] = pe.RetryCount
				}
			}
		}
		for _, msg := range msgs {
			if retries[msg.ID] > poisonDeliveryCap {
				slog.Error("redis-event-bus: dropping poison entry after repeated failed deliveries",
					"group", group, "id", msg.ID, "deliveries", retries[msg.ID])
				b.ack(ctx, group, msg.ID)
				continue
			}
			b.handleGroupMessage(ctx, group, handler, msg, true)
		}
		claimed += len(msgs)
		// XAUTOCLAIM is an iterative scan: the returned cursor resumes where
		// this call stopped, and "0-0" means the whole PEL has been covered.
		if next == "" || next == "0-0" {
			break
		}
		start = next
	}
	if claimed > 0 {
		// Stranded entries mean a consumer died between delivery and ack,
		// worth a WARN, not routine operation.
		slog.Warn("redis-event-bus: reclaimed stranded pending entries from a dead consumer",
			"group", group, "count", claimed)
	}
}

// pruneDeadConsumers deletes group consumers that have nothing pending and
// have been idle past the reclaim threshold: leftover per-process consumer IDs
// from dead instances that would otherwise accumulate forever. Deleting a
// zero-pending consumer is loss-free, even in the pathological case of a live
// but long-stalled consumer, XREADGROUP transparently recreates it on its next
// read.
func (b *RedisEventBus) pruneDeadConsumers(ctx context.Context, group string) {
	consumers, err := b.client.XInfoConsumers(ctx, b.stream, group).Result()
	if err != nil {
		if ctx.Err() == nil {
			b.reports.failed("consumers:"+group, "redis-event-bus: list consumers error", err, "group", group)
		}
		return
	}
	for _, c := range consumers {
		if c.Name == b.consumerID || c.Pending != 0 || c.Idle < b.reclaimMinIdle {
			continue
		}
		if err := b.client.XGroupDelConsumer(ctx, b.stream, group, c.Name).Err(); err != nil && ctx.Err() == nil {
			slog.Warn("redis-event-bus: delete dead consumer error", "group", group, "consumer", c.Name, "error", err)
		}
	}
}

// Unsubscribe stops one subscription's reader.
func (b *RedisEventBus) Unsubscribe(sub *platev.Subscription) {
	if sub == nil {
		return
	}
	b.mu.Lock()
	rs, ok := b.subs[sub.ID]
	if ok {
		delete(b.subs, sub.ID)
	}
	b.mu.Unlock()
	b.fanMu.Lock()
	delete(b.fanout, sub.ID)
	b.fanMu.Unlock()
	if ok {
		rs.cancel()
		<-rs.done
	}
}

// Close stops all readers and releases the connection.
func (b *RedisEventBus) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	subs := make([]*redisEventSub, 0, len(b.subs))
	for _, rs := range b.subs {
		subs = append(subs, rs)
	}
	b.subs = make(map[string]*redisEventSub)
	if b.tail != nil {
		subs = append(subs, b.tail)
		b.tail = nil
	}
	b.mu.Unlock()
	b.fanMu.Lock()
	b.fanout = make(map[string]*fanoutSub)
	b.fanMu.Unlock()

	b.stopTrim()
	<-b.trimDone

	// Every reader is told to stop before any is waited for.
	for _, rs := range subs {
		rs.cancel()
	}
	for _, rs := range subs {
		<-rs.done
	}
	// The handlers have stopped. A publish from elsewhere is either queued
	// before the publisher's last write or refused with a line.
	b.closePublisher()
	_ = b.client.Close()
}

func decodeEvent(msg redis.XMessage) (platev.Event, bool) {
	raw, ok := msg.Values["data"].(string)
	if !ok {
		return platev.Event{}, false
	}
	var ev platev.Event
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		slog.Warn("redis-event-bus: decode error", "id", msg.ID, "error", err)
		return platev.Event{}, false
	}
	return ev, true
}

// dispatchEvent runs a group handler, turning a panic into an error so the
// entry stays pending rather than being acknowledged by a handler that never
// finished. The event's id is the correlation id of a panic's report.
func dispatchEvent(ctx context.Context, handler platev.GroupHandler, ev platev.Event) error {
	return observe.Contain(observe.WithRequestID(ctx, ev.ID), "event handler", func() error { return handler(ev) })
}

// dispatchFanout runs a fan-out handler. A tail read has no pending list, so a
// panic is contained and the read moves on.
func dispatchFanout(ctx context.Context, handler platev.EventHandler, ev platev.Event) {
	_ = observe.Contain(observe.WithRequestID(ctx, ev.ID), "event handler", func() error {
		handler(ev)
		return nil
	})
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

var _ platev.EventBus = (*RedisEventBus)(nil)
