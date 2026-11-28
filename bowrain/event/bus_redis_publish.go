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

// An event is lost in two cases, each logged with the event's id and type: the
// queue stays full for publishTimeout, or the bus closes and its last write
// fails.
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
)

// queuedEvent is one event waiting for the publisher: the bytes for the
// stream, and what a line about its loss names.
type queuedEvent struct {
	eventType platev.EventType
	data      []byte
	id        string
	project   string
	// refs is the ids the event's data names, as "key=value" pairs. It is
	// built at Publish, so nothing here reads the caller's map later.
	refs string
}

// Publish queues the event for the stream. See the note at the top of this
// file for what is promised. The MAXLEN cap keeps Redis bounded.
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
	qe := queuedEvent{eventType: ev.Type, data: data, id: ev.ID, project: ev.ProjectID, refs: eventRefs(ev.Data)}
	select {
	case <-b.pubStop:
		logLostEvent(qe, "the bus is closed")
		return
	default:
	}
	select {
	case b.queue <- qe:
		return
	default:
	}
	// The queue is full: Redis has not taken a write for a while. Wait for
	// room as long as one publish may take, then give the event up.
	timer := time.NewTimer(b.publishTimeout)
	defer timer.Stop()
	select {
	case b.queue <- qe:
	case <-b.pubStop:
		logLostEvent(qe, "the bus is closed")
	case <-timer.C:
		logLostEvent(qe, "the publish queue is full")
	}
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

// logLostEvent records one event the bus gave up, with its id, its type and
// the ids it names. Every lost event has its own line: the line is the only
// record that the event existed.
func logLostEvent(qe queuedEvent, why string) {
	slog.Error("redis-event-bus: event was not published and is lost",
		"event_id", qe.id, "event_type", qe.eventType, "project_id", qe.project,
		"refs", qe.refs, "reason", why)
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
		rest, err := b.writeBatch(client, batch)
		batch = rest
		if err == nil {
			retry = b.publishRetryMin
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
func (b *RedisEventBus) writeBatch(client *redis.Client, batch []queuedEvent) ([]queuedEvent, error) {
	ctx, cancel := context.WithTimeout(context.Background(), b.publishTimeout)
	defer cancel()
	pipe := client.Pipeline()
	cmds := make([]*redis.StringCmd, len(batch))
	for i, qe := range batch {
		cmds[i] = pipe.XAdd(ctx, &redis.XAddArgs{
			Stream: b.stream,
			MaxLen: eventStreamMaxLen,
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

// flushOnClose writes held and whatever is still queued once, and records
// what the server did not take as lost.
func (b *RedisEventBus) flushOnClose(client *redis.Client, held ...queuedEvent) {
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
		rest, err := b.writeBatch(client, batch[:n])
		if err != nil {
			for _, qe := range append(rest, batch[n:]...) {
				logLostEvent(qe, "the bus closed before Redis took the event")
			}
			return
		}
		batch = batch[n:]
	}
}
