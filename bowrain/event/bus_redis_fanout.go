package event

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/id"
	"github.com/redis/go-redis/v9"
)

// fanoutBuffer is how many events one fan-out subscriber may have waiting for
// its handler.
const fanoutBuffer = 1024

// fanoutWait is how long the tail waits, for one event, for room in the
// buffers that are full. A handler that is merely busy catches up within it
// and loses nothing. A subscriber that did not catch up must drain to
// fanoutLowMark before the tail waits for it again. One that hovers at a full
// buffer therefore costs the others one wait in all.
const (
	fanoutWait    = 50 * time.Millisecond
	fanoutLowMark = fanoutBuffer / 2
)

// fanoutSub is one Subscribe or SubscribeAll subscription. Every fan-out
// subscription is fed by the bus's one tail reader, so a hundred connected
// clients hold one Redis connection between them.
type fanoutSub struct {
	id        string
	eventType platev.EventType
	handler   platev.EventHandler
	// after is the stream head when the subscription began. Only entries
	// after it are delivered.
	after string
	ch    chan platev.Event
	// behind says the tail waited for room in ch in vain. The tail alone
	// reads and writes it.
	behind bool
	// waits counts the times the tail waited for room in ch.
	waits atomic.Int64
}

// addFanout registers a fan-out subscription and starts the tail reader when
// it is the first. The stream head is read before the subscription returns, so
// an event published the instant after is delivered and one published before
// is left out.
func (b *RedisEventBus) addFanout(eventType platev.EventType, handler platev.EventHandler) *platev.Subscription {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	sub := &platev.Subscription{ID: id.New(), EventType: eventType, Handler: handler}

	head := "0"
	headCtx, cancelHead := context.WithTimeout(context.Background(), b.publishTimeout)
	if info, err := b.client.XInfoStream(headCtx, b.stream).Result(); err == nil {
		head = info.LastGeneratedID
	}
	cancelHead()

	fs := &fanoutSub{id: sub.ID, eventType: eventType, handler: handler, after: head, ch: make(chan platev.Event, fanoutBuffer)}
	ctx, cancel := context.WithCancel(context.Background())
	rs := &redisEventSub{cancel: cancel, done: make(chan struct{})}
	b.subs[sub.ID] = rs

	b.fanMu.Lock()
	b.fanout[sub.ID] = fs
	b.fanMu.Unlock()
	b.logReaders("redis-event-bus: fanout subscriber started", b.groupReaders.Load(), b.fanoutSubs.Add(1),
		"subscriber_id", sub.ID, "event_type", eventType)
	go func() {
		defer close(rs.done)
		defer func() {
			b.logReaders("redis-event-bus: fanout subscriber ended", b.groupReaders.Load(), b.fanoutSubs.Add(-1),
				"subscriber_id", sub.ID, "event_type", eventType)
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-fs.ch:
				dispatchFanout(ctx, fs.handler, ev)
			}
		}
	}()

	if b.tail == nil {
		tailCtx, cancelTail := context.WithCancel(context.Background())
		b.tail = &redisEventSub{cancel: cancelTail, done: make(chan struct{})}
		go b.runFanoutTail(tailCtx, b.tail, head)
	}
	return sub
}

// runFanoutTail reads the stream from lastID on a connection of its own and
// hands each event to the fan-out subscriptions it is for.
func (b *RedisEventBus) runFanoutTail(ctx context.Context, rs *redisEventSub, lastID string) {
	defer close(rs.done)
	reader, closeReader := b.newReader(ctx)
	defer closeReader()
	for {
		if ctx.Err() != nil {
			return
		}
		res, err := reader.XRead(ctx, &redis.XReadArgs{
			Streams: []string{b.stream, lastID},
			Count:   64,
			Block:   eventReadBlock,
		}).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				b.reports.cleared("fanout-read", "redis-event-bus: fanout read error")
				continue // block timed out with nothing new
			}
			if ctx.Err() != nil {
				return
			}
			b.reports.failed("fanout-read", "redis-event-bus: fanout read error", err)
			sleepCtx(ctx, time.Second)
			continue
		}
		b.reports.cleared("fanout-read", "redis-event-bus: fanout read error")
		for _, st := range res {
			for _, msg := range st.Messages {
				lastID = msg.ID
				if ev, ok := decodeEvent(msg); ok {
					b.deliverFanout(ctx, msg.ID, ev)
				}
			}
		}
	}
}

// deliverFanout queues ev for every fan-out subscription it is for. It holds
// no lock while it sends, so a subscriber that does not read delays neither
// the others nor a subscribe or an unsubscribe.
//
// A subscriber whose buffer is full is waited for, and all such subscribers
// share one wait of fanoutWait for the event. One that still has no room is
// marked behind and loses the event. A subscriber that is behind loses its
// events at once, until its buffer has drained to fanoutLowMark.
func (b *RedisEventBus) deliverFanout(ctx context.Context, msgID string, ev platev.Event) {
	b.fanMu.Lock()
	subs := make([]*fanoutSub, 0, len(b.fanout))
	for _, fs := range b.fanout {
		if fs.eventType != "" && ev.Type != fs.eventType {
			continue
		}
		if streamIDAfter(msgID, fs.after) {
			subs = append(subs, fs)
		}
	}
	b.fanMu.Unlock()

	var full []*fanoutSub
	for _, fs := range subs {
		if fs.behind {
			if len(fs.ch) > fanoutLowMark {
				b.dropFanout(fs, ev)
				continue
			}
			fs.behind = false
		}
		select {
		case fs.ch <- ev:
		default:
			full = append(full, fs)
		}
	}
	if len(full) == 0 {
		return
	}
	wait, cancel := context.WithTimeout(ctx, fanoutWait)
	defer cancel()
	for _, fs := range full {
		fs.waits.Add(1)
		select {
		case fs.ch <- ev:
		case <-wait.Done():
			fs.behind = true
			b.dropFanout(fs, ev)
		}
	}
}

// dropFanout counts one event a subscriber that is behind did not get.
func (b *RedisEventBus) dropFanout(fs *fanoutSub, ev platev.Event) {
	b.reports.failed("fanout-full", "redis-event-bus: fanout subscriber is behind; event dropped",
		errFanoutBehind, "subscriber_id", fs.id, "event_type", ev.Type)
}

var errFanoutBehind = errors.New("subscriber buffer is full")

// streamIDAfter reports whether stream entry id a was written after b. An id
// is "<milliseconds>-<sequence>", and an id that does not parse sorts first.
func streamIDAfter(a, b string) bool {
	ams, aseq := splitStreamID(a)
	bms, bseq := splitStreamID(b)
	if ams != bms {
		return ams > bms
	}
	return aseq > bseq
}

func splitStreamID(s string) (ms, seq uint64) {
	head, tail, _ := strings.Cut(s, "-")
	ms, _ = strconv.ParseUint(head, 10, 64)
	seq, _ = strconv.ParseUint(tail, 10, 64)
	return ms, seq
}
