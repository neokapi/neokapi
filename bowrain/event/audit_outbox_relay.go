package event

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
)

// AuditOutboxRelay appends the audit intents the bus did not deliver.
//
// A write that stages its audit event (package auditoutbox) leaves a row in
// audit_outbox on its own transaction. The bus consumer deletes that row when
// it appends the event. A row still there after the grace period belongs to an
// event whose publish was lost, or whose delivery never finished, and the relay
// appends it through the same chained insert the consumer uses.
//
// Each intent is relayed on a transaction of its own that locks the outbox row
// (FOR UPDATE SKIP LOCKED) before the chain, appends the row and deletes the
// intent. A consumer delivering the same event at that moment waits on the
// row lock and then finds nothing to delete, and its insert conflicts on the
// event id. So the row is written once, and server instances running the
// relay side by side never take the same intent.
type AuditOutboxRelay struct {
	logger   *AuditLogger
	grace    time.Duration
	interval time.Duration
	batch    int
	done     chan struct{}
	stopped  chan struct{}
}

// Defaults for the relay. The grace period gives the bus time to deliver an
// event before the relay appends it; the bus normally writes the row within a
// second.
const (
	DefaultAuditOutboxGrace    = time.Minute
	DefaultAuditOutboxInterval = 30 * time.Second
	defaultAuditOutboxBatch    = 200
)

// NewAuditOutboxRelay returns a relay over logger's database. Start runs it.
func NewAuditOutboxRelay(logger *AuditLogger, grace, interval time.Duration) *AuditOutboxRelay {
	if grace <= 0 {
		grace = DefaultAuditOutboxGrace
	}
	if interval <= 0 {
		interval = DefaultAuditOutboxInterval
	}
	return &AuditOutboxRelay{logger: logger, grace: grace, interval: interval, batch: defaultAuditOutboxBatch}
}

// Start runs the relay on its interval until Close.
func (r *AuditOutboxRelay) Start() {
	r.done = make(chan struct{})
	r.stopped = make(chan struct{})
	go r.loop()
}

// Close stops the relay and waits for a pass in progress to end.
func (r *AuditOutboxRelay) Close() {
	if r == nil || r.done == nil {
		return
	}
	close(r.done)
	<-r.stopped
}

func (r *AuditOutboxRelay) loop() {
	defer close(r.stopped)
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-r.done:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), r.interval)
			n, err := r.RelayOnce(ctx)
			cancel()
			switch {
			case err != nil:
				slog.Warn("audit outbox relay: pass failed", "relayed", n, "error", err)
			case n > 0:
				slog.Warn("audit outbox relay: appended events the bus did not deliver", "count", n)
			}
		}
	}
}

// RelayOnce appends the intents older than the grace period, up to one batch,
// and returns how many it appended. An intent that cannot be appended is
// logged and left for the next pass; the others still go.
func (r *AuditOutboxRelay) RelayOnce(ctx context.Context) (int, error) {
	ids, err := r.due(ctx)
	if err != nil {
		return 0, err
	}
	relayed := 0
	var errs []error
	for _, eventID := range ids {
		ok, err := r.relay(ctx, eventID)
		if err != nil {
			slog.Warn("audit outbox relay: could not append an intent", "event_id", eventID, "error", err)
			errs = append(errs, err)
			continue
		}
		if ok {
			relayed++
		}
	}
	return relayed, errors.Join(errs...)
}

// due lists the intents past the grace period, oldest first. The age is
// measured on the database's clock, the clock that stamped created_at.
func (r *AuditOutboxRelay) due(ctx context.Context) ([]string, error) {
	rows, err := r.logger.db.QueryContext(ctx,
		`SELECT event_id FROM audit_outbox
		 WHERE created_at < NOW() - make_interval(secs => $1)
		 ORDER BY created_at, event_id LIMIT $2`,
		r.grace.Seconds(), r.batch)
	if err != nil {
		return nil, fmt.Errorf("list due audit intents: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// relay appends one intent and deletes it, on one transaction. It reports
// whether it appended a row: false when the intent is gone, another relay
// holds it, or the trail already holds its event (a consumer that settled no
// intent, such as one running a release without the outbox, appended it).
func (r *AuditOutboxRelay) relay(ctx context.Context, eventID string) (bool, error) {
	tx, err := r.logger.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin relay tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var payload string
	err = tx.QueryRowContext(ctx,
		`SELECT payload FROM audit_outbox WHERE event_id = $1 FOR UPDATE SKIP LOCKED`, eventID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock audit intent: %w", err)
	}
	ev, err := auditoutbox.Decode(payload)
	if err != nil {
		return false, err
	}
	if ev.ID != eventID {
		return false, fmt.Errorf("audit intent %s records event %q", eventID, ev.ID)
	}
	dataJSON, beforeJSON, afterJSON := auditFields(ev)
	appended, err := appendChained(ctx, tx, ev, chainKeyFor(ev), dataJSON, beforeJSON, afterJSON)
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM audit_outbox WHERE event_id = $1`, eventID); err != nil {
		return false, fmt.Errorf("delete relayed audit intent: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit relayed audit intent: %w", err)
	}
	return appended, nil
}
