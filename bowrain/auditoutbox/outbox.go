// Package auditoutbox records the audit trail's intent on the transaction of
// the change it describes.
//
// An audited change commits in its own transaction, and its event is published
// on the bus once that transaction has committed. A process that dies between
// the two, or a bus that refuses the event, leaves a change with no audit row,
// and the chain over the gap verifies as cleanly as one with nothing missing.
//
// The outbox closes that window. A writer stages the event it will publish,
// stamped with its id and time, before it writes. The store writes every
// staged event into audit_outbox on the transaction that makes the change, so
// the intent commits with the change or not at all. The event is then
// published as before. The audit consumer deletes the intent when it appends
// the row, and a relay (event.AuditOutboxRelay) appends any intent still
// waiting after a grace period. Both append through the same chained insert,
// keyed on the event id, so the row is written once whichever path reaches it
// first.
//
// A store that has no transaction hook leaves the staged events unwritten, and
// the writer publishes them as it always has: the outbox adds durability where
// it is wired and changes nothing where it is not.
package auditoutbox

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/id"
)

// Batch holds the events staged for the next write on a context. It is shared
// by every layer that handles the write (a handler, the store decorator, the
// store itself), so a layer can stage an event the transaction learns about
// before it commits.
type Batch struct {
	mu      sync.Mutex
	pending []*Intent
}

// Intent is one staged event.
type Intent struct {
	batch *Batch
	ev    platev.Event
	// written is set once a transaction has written the intent's row, and
	// settled once the writer no longer wants it written (published or
	// dropped).
	written bool
	settled bool
}

type batchKey struct{}

// Ensure returns ctx carrying a batch, and the batch. A batch ctx already
// carries is reused, so every layer of one write stages into the same batch.
func Ensure(ctx context.Context) (context.Context, *Batch) {
	if b := From(ctx); b != nil {
		return ctx, b
	}
	b := &Batch{}
	return context.WithValue(ctx, batchKey{}, b), b
}

// From returns the batch ctx carries, or nil.
func From(ctx context.Context) *Batch {
	b, _ := ctx.Value(batchKey{}).(*Batch)
	return b
}

// Stamp gives ev the id and time it is recorded under. Both are fixed before
// the write, so the outbox row and the published event name the same fact.
func Stamp(ev platev.Event) platev.Event {
	if ev.ID == "" {
		ev.ID = id.New()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	return ev
}

// Stage stamps ev and adds it to ctx's batch, creating one when ctx carries
// none. The returned context carries the batch; pass it to the write.
func Stage(ctx context.Context, ev platev.Event) (context.Context, *Intent) {
	ctx, b := Ensure(ctx)
	return ctx, b.Stage(ev)
}

// Stage stamps ev and adds it to the batch.
func (b *Batch) Stage(ev platev.Event) *Intent {
	in := &Intent{batch: b, ev: Stamp(ev)}
	b.mu.Lock()
	b.pending = append(b.pending, in)
	b.mu.Unlock()
	return in
}

// Event is the staged event, with the id and time its outbox row carries.
func (in *Intent) Event() platev.Event { return in.ev }

// Written reports whether a transaction wrote the intent's outbox row. A
// transaction that wrote it and then failed to commit leaves it reported as
// written; the writer sees the failure and drops the intent.
func (in *Intent) Written() bool {
	in.batch.mu.Lock()
	defer in.batch.mu.Unlock()
	return in.written
}

// Settle takes the intent out of the batch, so no later transaction on the
// same context writes it. Call it once the write has returned, whether the
// event is then published (the write succeeded) or not (it failed).
func (in *Intent) Settle() {
	in.batch.mu.Lock()
	in.settled = true
	in.batch.mu.Unlock()
}

// take returns the intents still to be written, marks them written and empties
// the batch.
func (b *Batch) take() []*Intent {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []*Intent
	for _, in := range b.pending {
		if in.settled || in.written {
			continue
		}
		in.written = true
		out = append(out, in)
	}
	b.pending = nil
	return out
}

// Write writes the events staged on ctx into audit_outbox, on ex. Call it on
// the transaction that makes the change, before it commits. It writes nothing
// when ctx carries no batch.
func Write(ctx context.Context, ex storage.Execer) error {
	b := From(ctx)
	if b == nil {
		return nil
	}
	intents := b.take()
	evs := make([]platev.Event, len(intents))
	for i, in := range intents {
		evs[i] = in.ev
	}
	return WriteEvents(ctx, ex, evs...)
}

// WriteEvents writes evs into audit_outbox on ex. Each must already be stamped
// (Stamp). An event whose id the outbox holds is written once.
func WriteEvents(ctx context.Context, ex storage.Execer, evs ...platev.Event) error {
	for _, ev := range evs {
		if ev.ID == "" {
			return fmt.Errorf("audit outbox: event %s has no id", ev.Type)
		}
		payload, err := json.Marshal(ev)
		if err != nil {
			return fmt.Errorf("audit outbox: encode event %s: %w", ev.ID, err)
		}
		// created_at is the database's clock, which is the clock the relay's
		// grace period and the gap report compare it with.
		if _, err := ex.ExecContext(ctx,
			`INSERT INTO audit_outbox (event_id, event_type, project_id, workspace_id, payload)
			 VALUES ($1, $2, $3, $4, $5)
			 ON CONFLICT (event_id) DO NOTHING`,
			ev.ID, string(ev.Type), ev.ProjectID, ev.WorkspaceID, string(payload)); err != nil {
			return fmt.Errorf("audit outbox: write event %s: %w", ev.ID, err)
		}
	}
	return nil
}

// Decode reads an outbox row's payload back into the event it records.
func Decode(payload string) (platev.Event, error) {
	var ev platev.Event
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		return ev, fmt.Errorf("audit outbox: decode payload: %w", err)
	}
	return ev, nil
}
