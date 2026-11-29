package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

// EventClaim is one consumer's record of acting on one event.
type EventClaim struct {
	Consumer  string
	EventID   string
	ClaimedAt time.Time
	// Settled is true once the act has ended, whether it succeeded or not.
	Settled bool
	// Error is the reason the act failed, empty for one that succeeded or has
	// not ended. It is free text that can carry a credential or an upstream
	// body, so it is kept in the row and never logged.
	Error string
	// ErrorClass is a short code for the kind of failure, set by the act
	// ("start_run", "forge_delivery"), and safe to log.
	ErrorClass string
}

// EventClaimStore records which event consumers have acted on which events,
// so a consumer acts once on an event the bus delivers more than once. Every
// timestamp is the database's own clock, so a comparison never mixes it with
// the server process's.
type EventClaimStore struct {
	db *sql.DB
}

// NewEventClaimStore returns a claim store over the server's PostgreSQL
// database.
func NewEventClaimStore(db *sql.DB) *EventClaimStore {
	return &EventClaimStore{db: db}
}

// Claim takes consumer's claim on eventID. taken is true when this call
// inserted the claim, and the caller may act. When the claim was already held,
// taken is false and prior is the claim as it stands, so the caller can tell
// an act that ended from one that stopped part way.
func (s *EventClaimStore) Claim(ctx context.Context, consumer, eventID string) (taken bool, prior *EventClaim, err error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO event_claims (consumer, event_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		consumer, eventID)
	if err != nil {
		return false, nil, fmt.Errorf("claim event %s for %s: %w", eventID, consumer, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, nil, fmt.Errorf("claim event %s for %s: %w", eventID, consumer, err)
	}
	if n > 0 {
		return true, nil, nil
	}
	c, err := s.get(ctx, consumer, eventID)
	if err != nil {
		return false, nil, err
	}
	return false, c, nil
}

// Settle records that the act behind a claim has ended. A non-nil actErr is
// kept as the claim's error, with class as its error class.
func (s *EventClaimStore) Settle(ctx context.Context, consumer, eventID, class string, actErr error) error {
	msg := ""
	if actErr != nil {
		msg = actErr.Error()
	} else {
		class = ""
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE event_claims SET settled_at = NOW(), error = $3, error_class = $4
		 WHERE consumer = $1 AND event_id = $2`,
		consumer, eventID, msg, class)
	if err != nil {
		return fmt.Errorf("settle event %s for %s: %w", eventID, consumer, err)
	}
	return nil
}

// Release drops a claim whose act never started, so a later delivery of the
// event may act.
func (s *EventClaimStore) Release(ctx context.Context, consumer, eventID string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM event_claims WHERE consumer = $1 AND event_id = $2 AND settled_at IS NULL`,
		consumer, eventID)
	if err != nil {
		return fmt.Errorf("release event %s for %s: %w", eventID, consumer, err)
	}
	return nil
}

// TakeUnreported marks up to limit claims as reported and returns them, oldest
// first. A claim is due for a report once: when its act never ended and it was
// taken more than stale ago (an act that stopped part way, most likely in a
// process that exited), or when its act ended in an error. Two sweepers on two
// instances take disjoint rows.
func (s *EventClaimStore) TakeUnreported(ctx context.Context, stale time.Duration, limit int) ([]EventClaim, error) {
	rows, err := s.db.QueryContext(ctx,
		`UPDATE event_claims c SET reported_at = NOW()
		 FROM (
			SELECT consumer, event_id FROM event_claims
			WHERE reported_at IS NULL
			  AND ((settled_at IS NULL AND claimed_at < NOW() - make_interval(secs => $1))
			    OR (settled_at IS NOT NULL AND error <> ''))
			ORDER BY claimed_at LIMIT $2
			FOR UPDATE SKIP LOCKED
		 ) due
		 WHERE c.consumer = due.consumer AND c.event_id = due.event_id
		 RETURNING c.consumer, c.event_id, c.claimed_at, c.settled_at IS NOT NULL, c.error, c.error_class`,
		stale.Seconds(), limit)
	if err != nil {
		return nil, fmt.Errorf("take unreported event claims: %w", err)
	}
	defer rows.Close()
	var out []EventClaim
	for rows.Next() {
		var c EventClaim
		if err := rows.Scan(&c.Consumer, &c.EventID, &c.ClaimedAt, &c.Settled, &c.Error, &c.ErrorClass); err != nil {
			return nil, fmt.Errorf("take unreported event claims: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b EventClaim) int { return a.ClaimedAt.Compare(b.ClaimedAt) })
	return out, nil
}

// DeleteOlderThan removes claims taken more than age ago. An event that old
// has left the bus, so no delivery can need its claim.
func (s *EventClaimStore) DeleteOlderThan(ctx context.Context, age time.Duration) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM event_claims WHERE claimed_at < NOW() - make_interval(secs => $1)`,
		age.Seconds())
	if err != nil {
		return 0, fmt.Errorf("prune event claims: %w", err)
	}
	return res.RowsAffected()
}

func (s *EventClaimStore) get(ctx context.Context, consumer, eventID string) (*EventClaim, error) {
	c := EventClaim{Consumer: consumer, EventID: eventID}
	var settled sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT claimed_at, settled_at, error, error_class FROM event_claims WHERE consumer = $1 AND event_id = $2`,
		consumer, eventID).Scan(&c.ClaimedAt, &settled, &c.Error, &c.ErrorClass)
	if errors.Is(err, sql.ErrNoRows) {
		// Released between the insert and this read: report it as held, with
		// nothing known about it, rather than act a second time.
		return &c, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read event claim %s for %s: %w", eventID, consumer, err)
	}
	c.Settled = settled.Valid
	return &c, nil
}
