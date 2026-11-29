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
// An intent records a change that committed, never one that rolled back: it
// is written only on the change's transaction (Commit), and a write that
// fails before its commit leaves it pending for a retry on the same context.
// Each audited write is one transaction, so a caller never sees an error for
// a change whose intent committed, except when the database never answered
// the COMMIT itself (see Commit).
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
	mu     sync.Mutex
	staged []*Intent
}

// Intent is one staged event.
type Intent struct {
	batch *Batch
	ev    platev.Event
	// written is set once a committed transaction has written the
	// intent's row, and settled once the writer no longer wants it written
	// (published or dropped).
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
	b.staged = append(b.staged, in)
	b.mu.Unlock()
	return in
}

// Event is the staged event, with the id and time its outbox row carries.
func (in *Intent) Event() platev.Event { return in.ev }

// Written reports whether a committed transaction wrote the intent's outbox
// row.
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

// pending returns the intents still to be written. They stay pending until a
// transaction that wrote them commits (Commit), so a write that rolls back and
// is retried on the same context writes them again.
func (b *Batch) pending() []*Intent {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []*Intent
	keep := b.staged[:0]
	for _, in := range b.staged {
		if in.settled || in.written {
			continue
		}
		out = append(out, in)
		keep = append(keep, in)
	}
	b.staged = keep
	return out
}

// committed marks intents written once the transaction that wrote them has
// committed.
func (b *Batch) committed(intents []*Intent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, in := range intents {
		in.written = true
	}
}

// Tx is the transaction a store commits a change on.
type Tx interface {
	storage.Execer
	Commit() error
}

// Commit writes the events staged on ctx into audit_outbox on tx and commits
// tx. Call it in place of tx.Commit on the transaction that makes the change.
// The intents count as written only once the commit succeeds; a transaction
// that fails before or at its commit leaves them pending for a retry on the
// same context. A commit whose outcome the database never reported (the
// connection dropped during COMMIT) can still have landed. Its intent then
// landed with it, and the relay records a change the caller saw fail, which
// is the change that happened.
func Commit(ctx context.Context, tx Tx) error {
	var intents []*Intent
	if b := From(ctx); b != nil {
		intents = b.pending()
		evs := make([]platev.Event, len(intents))
		for i, in := range intents {
			evs[i] = in.ev
		}
		if err := WriteEvents(ctx, tx, evs...); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		b.committed(intents)
		return nil
	}
	return tx.Commit()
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
