package event

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// SIEMSink receives serialized audit events for forwarding to an external
// system (SIEM, log aggregator, cold storage). Implementations must be safe for
// use from a single goroutine.
type SIEMSink interface {
	// Export forwards one newline-delimited JSON event. It should return an
	// error on failure so the exporter can log it.
	Export(ctx context.Context, ndjson []byte) error
}

// HTTPSink posts each event as a JSON body to a webhook URL.
type HTTPSink struct {
	URL     string
	Headers map[string]string
	Client  *http.Client
}

// Export posts one event to the webhook.
func (s *HTTPSink) Export(ctx context.Context, ndjson []byte) error {
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, bytes.NewReader(ndjson))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return &SIEMStatusError{Status: resp.StatusCode}
	}
	return nil
}

// Target is the sink's scheme and host, the part of its URL that is safe to
// log. The rest (user information, path, query) can carry a credential.
func (s *HTTPSink) Target() string {
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" {
		return "unparseable"
	}
	return u.Scheme + "://" + u.Host
}

// SIEMStatusError is a sink's answer with a non-success HTTP status.
type SIEMStatusError struct{ Status int }

func (e *SIEMStatusError) Error() string {
	return fmt.Sprintf("siem sink returned status %d", e.Status)
}

// siemTarget is implemented by a sink that can name where it sends, safely.
type siemTarget interface{ Target() string }

// SIEMConsumer is the consumer group, and the claim consumer name, of the SIEM
// exporter.
const SIEMConsumer = "siem-exporter"

// SIEMExporter subscribes to all events and forwards them to a sink. It buffers
// events on a channel and forwards them from a single worker so it never blocks
// the event bus; on overflow it leaves the event pending rather than stall the
// system.
//
// With claims, each event is exported once however often the bus delivers it:
// the event is claimed before it is queued, and the claim is settled with the
// export's outcome. An event that was queued and never exported (the process
// exited first) keeps an unsettled claim, which the claim sweeper reports.
type SIEMExporter struct {
	bus    platev.EventBus
	sub    *platev.Subscription
	sink   SIEMSink
	claims EventClaims
	queue  chan platev.Event
	done   chan struct{}
	closed chan struct{}
}

// NewSIEMExporter starts an exporter forwarding all events to sink. A nil sink
// disables export (returns nil). claims may be nil, and each delivery is then
// exported.
func NewSIEMExporter(bus platev.EventBus, sink SIEMSink, claims EventClaims) *SIEMExporter {
	if bus == nil || sink == nil {
		return nil
	}
	e := &SIEMExporter{
		bus:    bus,
		sink:   sink,
		claims: claims,
		queue:  make(chan platev.Event, 1024),
		done:   make(chan struct{}),
		closed: make(chan struct{}),
	}
	e.sub = bus.SubscribeGroup(SIEMConsumer, e.enqueue)
	go e.loop()
	return e
}

// enqueue claims the event and hands it to the forwarding worker. An event
// already claimed was exported, or is being exported, by an earlier delivery,
// and is not queued again. A claim that cannot be taken, and a full queue, are
// reported as failures so the event stays pending rather than being dropped.
// Back-pressure on the group is the right answer to a sink that cannot keep
// up: the alternative is an export stream with holes in it and no record of
// where they are.
func (e *SIEMExporter) enqueue(ev platev.Event) error {
	ctx := context.Background()
	ok, err := ClaimEvent(ctx, e.claims, SIEMConsumer, ev)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	select {
	case e.queue <- ev:
		return nil
	default:
		// Nothing was sent, so the claim goes and the redelivery exports.
		ReleaseEvent(ctx, e.claims, SIEMConsumer, ev)
		slog.Warn("siem-exporter: queue full, leaving event pending", "event_id", ev.ID, "event_type", ev.Type)
		return errors.New("siem export queue is full")
	}
}

func (e *SIEMExporter) loop() {
	defer close(e.closed)
	for {
		select {
		case <-e.done:
			return
		case ev := <-e.queue:
			line, err := json.Marshal(ev)
			if err != nil {
				SettleEvent(context.Background(), e.claims, SIEMConsumer, ev, ClassError("siem_encode", err))
				continue
			}
			line = append(line, '\n')
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err = e.sink.Export(ctx, line)
			if err != nil {
				e.logExportFailure(ev, err)
			}
			cancel()
			SettleEvent(context.Background(), e.claims, SIEMConsumer, ev, ClassError("siem_export", err))
		}
	}
}

// logExportFailure reports a failed export without the error's text: an HTTP
// client error embeds the request URL, and a sink URL can carry a credential
// in its user information, path or query. The line names the error class, the
// HTTP status when the sink answered, and the sink's scheme and host. The full
// text is kept on the event's claim.
func (e *SIEMExporter) logExportFailure(ev platev.Event, err error) {
	attrs := []any{"event_id", ev.ID, "event_type", ev.Type, "error_class", "siem_export"}
	if status, ok := errors.AsType[*SIEMStatusError](err); ok {
		attrs = append(attrs, "status", status.Status)
	}
	if t, ok := e.sink.(siemTarget); ok {
		attrs = append(attrs, "sink", t.Target())
	}
	slog.Info("siem-exporter: export failed; full error in event_claims", attrs...)
}

// Close unsubscribes and stops the worker.
func (e *SIEMExporter) Close() {
	if e == nil {
		return
	}
	if e.sub != nil {
		e.bus.Unsubscribe(e.sub)
	}
	close(e.done)
	<-e.closed
}
