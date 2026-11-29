package event

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
)

// AuditOutboxRelay appends the audit intents the bus did not deliver.
//
// A write that stages its audit event (package auditoutbox) leaves a row in
// audit_outbox, which the bus consumer deletes when it appends the event. A
// row still there after the grace period lost its publish or its delivery, and
// the relay appends it through the consumer's chained insert.
//
// Each intent is relayed on its own transaction, which locks the outbox row
// (FOR UPDATE SKIP LOCKED) before the chain, appends the row and deletes the
// intent. A consumer delivering the same event waits on that lock and then
// conflicts on the event id, so the row is written once, and two relays never
// take the same intent.
//
// An intent the relay cannot append is retried with a growing delay and
// parked after maxAttempts, so it never holds back the intents behind it.
type AuditOutboxRelay struct {
	logger      *AuditLogger
	grace       time.Duration
	interval    time.Duration
	batch       int
	maxAttempts int
	backoff     time.Duration // the first retry's delay; each later one doubles, up to maxBackoff
	done        chan struct{}
	stopped     chan struct{}
}

// Defaults for the relay. The grace period gives the bus time to deliver an
// event before the relay appends it; the bus normally writes the row within a
// second.
const (
	DefaultAuditOutboxGrace    = time.Minute
	DefaultAuditOutboxInterval = 30 * time.Second
	defaultAuditOutboxBatch    = 200
	defaultAuditOutboxAttempts = 10
	defaultAuditOutboxBackoff  = 30 * time.Second
	maxAuditOutboxBackoff      = time.Hour
)

// NewAuditOutboxRelay returns a relay over logger's database. Start runs it.
func NewAuditOutboxRelay(logger *AuditLogger, grace, interval time.Duration) *AuditOutboxRelay {
	if grace <= 0 {
		grace = DefaultAuditOutboxGrace
	}
	if interval <= 0 {
		interval = DefaultAuditOutboxInterval
	}
	return &AuditOutboxRelay{
		logger: logger, grace: grace, interval: interval, batch: defaultAuditOutboxBatch,
		maxAttempts: defaultAuditOutboxAttempts, backoff: defaultAuditOutboxBackoff,
	}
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
			parked, ferr := r.recordFailure(ctx, eventID, err)
			slog.Warn("audit outbox relay: could not append an intent", "event_id", eventID, "parked", parked, "error", err)
			errs = append(errs, errors.Join(err, ferr))
			continue
		}
		if ok {
			relayed++
		}
	}
	return relayed, errors.Join(errs...)
}

// due lists the intents past the grace period, oldest first, leaving out
// parked intents and those waiting out a retry delay. Every time is the
// database's clock, the clock that stamped created_at.
func (r *AuditOutboxRelay) due(ctx context.Context) ([]string, error) {
	rows, err := r.logger.db.QueryContext(ctx,
		`SELECT event_id FROM audit_outbox
		 WHERE parked_at IS NULL
		   AND created_at < NOW() - make_interval(secs => $1)
		   AND (next_attempt_at IS NULL OR next_attempt_at <= NOW())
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

// recordFailure notes a failed append on the intent: one more attempt, the
// error, and the time of the next try, doubling from the first delay. The
// attempt that reaches maxAttempts parks the intent. It reports whether the
// intent is now parked.
func (r *AuditOutboxRelay) recordFailure(ctx context.Context, eventID string, cause error) (bool, error) {
	var parked bool
	err := r.logger.db.QueryRowContext(ctx,
		`UPDATE audit_outbox SET
			attempts = attempts + 1,
			last_error = $2,
			next_attempt_at = NOW() + LEAST(
				make_interval(secs => $3 * power(2, LEAST(attempts, 30))),
				make_interval(secs => $4)),
			parked_at = CASE WHEN attempts + 1 >= $5 THEN NOW() END
		 WHERE event_id = $1
		 RETURNING parked_at IS NOT NULL`,
		eventID, failureText(cause), r.backoff.Seconds(), maxAuditOutboxBackoff.Seconds(), r.maxAttempts).Scan(&parked)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("record failed audit intent %s: %w", eventID, err)
	}
	return parked, nil
}

// failureText is an error as the outbox row keeps it: no NUL, which a TEXT
// column refuses, and at most 2000 bytes.
func failureText(err error) string {
	s := strings.ReplaceAll(err.Error(), "\x00", "")
	if len(s) > 2000 {
		s = s[:2000]
	}
	return s
}
