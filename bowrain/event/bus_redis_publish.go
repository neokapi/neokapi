package event

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/id"
	"github.com/redis/go-redis/v9"
)

// What Publish promises.
//
// Publish queues the event and returns. One publisher goroutine writes the
// queue to the stream in order, on a connection of its own, so a caller never
// waits for Redis. While Redis does not answer, the publisher keeps what it
// holds and tries again, so an outage delays events.

// An event is lost in two cases, each logged on a line of its own: the queue
// is full and stays full for publishFullWait, or the bus closes and its last
// writes do not finish within closeFlushTimeout. A process that is killed
// loses every event still queued, with no line.
// The audit log reads every event, so a lost event is a missing audit row. A
// producer that must not lose one records it in its own transaction.

const (
	// publishQueueSize is how many events wait for the publisher at most.
	publishQueueSize = 4096
	// publishBatch is how many queued events one round trip carries.
	publishBatch = 128
	// A failed write is tried again after publishRetryMin, doubling with each
	// failure in a row up to publishRetryMax.
	publishRetryMin = time.Second
	publishRetryMax = 30 * time.Second

	// publishFullWait is how long a publish waits for room in a full queue.
	// One write carries publishBatch events in about a millisecond, so while
	// Redis answers this is room for a burst of several thousand. While Redis
	// does not answer no room comes, and only the first publish to find the
	// queue full waits: the ones after it give up at once until a write
	// succeeds. A caller therefore never waits a publish timeout per event.
	publishFullWait = 50 * time.Millisecond

	// closeFlushTimeout bounds the publisher's last writes when the bus
	// closes. ECS stops a task 30 s after SIGTERM, its default, which the
	// task definitions do not change. The bus takes five of them and leaves
	// the rest to the other shutdown phases.
	closeFlushTimeout = 5 * time.Second
)

// queuedEvent is one event waiting for the publisher: the bytes for the
// stream, and what a line about its loss names. The names are taken at
// Publish, so nothing reads the caller's event later.
type queuedEvent struct {
	eventType platev.EventType
	data      []byte
	id        string
	project   string
	actor     string
	source    string
	refs      string
}

// Publish queues the event for the stream. See the note at the top of this
// file for what is promised. Each append caps the stream at the hard cap, a
// backstop; the bus trims it below the slowest consumer group long before
// (bus_redis_trim.go).
//
// It holds the publish gate while it hands the event over, and Close takes the
// gate before the publisher's last write. So an event is either queued before
// that write or refused with a line. None is queued after it.
func (b *RedisEventBus) Publish(ev platev.Event) {
	if ev.ID == "" {
		ev.ID = id.New()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	data, err := json.Marshal(ev)
	if err != nil {
		slog.Warn("redis-event-bus: marshal error", "error", err)
		return
	}
	qe := queuedEvent{
		eventType: ev.Type, data: data, id: ev.ID, project: ev.ProjectID,
		actor: actorID(ev.Actor), source: ev.Source, refs: eventRefs(ev.Data),
	}

	b.pubGate.RLock()
	defer b.pubGate.RUnlock()
	if b.pubClosed {
		logLostEvent(qe, "the bus is closed")
		return
	}
	select {
	case b.queue <- qe:
		return
	default:
	}
	// The queue is full. A burst clears within publishFullWait. An outage
	// does not, and after the first publish has found that out the rest give
	// their events up at once.
	if b.queueStuck.Load() {
		logLostEvent(qe, "the publish queue is full")
		return
	}
	timer := time.NewTimer(b.publishFullWait)
	defer timer.Stop()
	select {
	case b.queue <- qe:
	case <-timer.C:
		b.queueStuck.Store(true)
		logLostEvent(qe, "the publish queue is full")
	}
}

// closePublisher refuses further publishes, waits for the ones in flight, and
// has the publisher write what is queued and stop.
func (b *RedisEventBus) closePublisher() {
	b.pubGate.Lock()
	b.pubClosed = true
	b.pubGate.Unlock()
	close(b.pubStop)
	<-b.pubDone
}

// eventRefs lists the ids an event's data names, sorted.
func eventRefs(data map[string]string) string {
	var refs []string
	for key, value := range data {
		if value != "" && (key == "id" || strings.HasSuffix(key, "_id")) {
			refs = append(refs, key+"="+value)
		}
	}
	slices.Sort(refs)
	return strings.Join(refs, " ")
}

// actorID is the event's actor when it is an id. An address is left out: the
// line goes to the log, which holds no personal data of its own.
func actorID(actor string) string {
	if strings.ContainsAny(actor, "@ ") {
		return ""
	}
	return actor
}

// logLostEvent records one event the bus gave up. Every lost event has its own
// line. The line names the event and nothing the event carries: its id and
// type, its project, its actor's id, its source and the ids its data names.
// The event's data, its before and after states and its request details stay
// out of the log.
func logLostEvent(qe queuedEvent, why string) {
	slog.Error("redis-event-bus: event was not published and is lost",
		"event_id", qe.id, "event_type", qe.eventType, "project_id", qe.project, "refs", qe.refs,
		"actor_id", qe.actor, "source", qe.source, "reason", why)
}

// runPublisher writes the queue to the stream until the bus closes, then
// writes what is left once.
func (b *RedisEventBus) runPublisher() {
	defer close(b.pubDone)
	client := redis.NewClient(b.connOptions(publisherClientPrefix))
	defer func() { _ = client.Close() }()

	var batch []queuedEvent
	retry := b.publishRetryMin
	for {
		if len(batch) == 0 {
			select {
			case <-b.pubStop:
				b.flushOnClose(client)
				return
			case qe := <-b.queue:
				batch = append(batch, qe)
			}
		}
		batch = b.fillBatch(batch)
		rest, err := b.writeBatch(context.Background(), client, batch)
		batch = rest
		if err == nil {
			retry = b.publishRetryMin
			b.queueStuck.Store(false)
			b.reports.cleared("publish", "redis-event-bus: publish error")
			continue
		}
		b.reports.failed("publish", "redis-event-bus: publish error", err, "waiting", len(batch)+len(b.queue))
		select {
		case <-b.pubStop:
			b.flushOnClose(client, batch...)
			return
		case <-time.After(retry):
		}
		retry = min(2*retry, publishRetryMax)
	}
}

// fillBatch adds the events already queued to batch, up to publishBatch.
func (b *RedisEventBus) fillBatch(batch []queuedEvent) []queuedEvent {
	for len(batch) < publishBatch {
		select {
		case qe := <-b.queue:
			batch = append(batch, qe)
		default:
			return batch
		}
	}
	return batch
}

// writeBatch appends batch to the stream in one round trip. It returns the
// events the server did not take, in order, with the first error.
func (b *RedisEventBus) writeBatch(parent context.Context, client *redis.Client, batch []queuedEvent) ([]queuedEvent, error) {
	ctx, cancel := context.WithTimeout(parent, b.publishTimeout)
	defer cancel()
	pipe := client.Pipeline()
	cmds := make([]*redis.StringCmd, len(batch))
	for i, qe := range batch {
		cmds[i] = pipe.XAdd(ctx, &redis.XAddArgs{
			Stream: b.stream,
			// The backstop: the stream stays bounded even when no trim runs.
			// The trimmer keeps it well below this (bus_redis_trim.go).
			MaxLen: b.hardCap,
			Approx: true,
			Values: map[string]any{"data": qe.data, "type": string(qe.eventType)},
		})
	}
	_, execErr := pipe.Exec(ctx)
	var rest []queuedEvent
	var firstErr error
	for i, cmd := range cmds {
		if err := cmd.Err(); err != nil {
			rest = append(rest, batch[i])
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if firstErr == nil && execErr != nil && len(rest) == 0 {
		// The round trip failed before any command had an answer.
		return batch, execErr
	}
	return rest, firstErr
}

// flushOnClose writes held and whatever is still queued, within
// closeFlushTimeout for all of it, and logs each event the server did not
// take as lost.
func (b *RedisEventBus) flushOnClose(client *redis.Client, held ...queuedEvent) {
	ctx, cancel := context.WithTimeout(context.Background(), b.closeFlush)
	defer cancel()
	batch := held
	for {
		select {
		case qe := <-b.queue:
			batch = append(batch, qe)
			continue
		default:
		}
		break
	}
	for len(batch) > 0 {
		n := min(len(batch), publishBatch)
		rest, err := b.writeBatch(ctx, client, batch[:n])
		if err != nil {
			for _, qe := range append(rest, batch[n:]...) {
				logLostEvent(qe, "the bus closed before Redis took the event")
			}
			return
		}
		batch = batch[n:]
	}
}
