package event

import (
	"context"
	"errors"
	"log/slog"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/observe"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// EventClaims is how a consumer acts once on an event the bus delivers more
// than once. The Redis bus delivers at least once: an entry whose handler
// failed, whose acknowledgement was lost, or whose consumer exited mid-handler
// is delivered again. A consumer whose act is not safe to repeat claims the
// event before it acts, and a delivery that finds the claim held skips the act.
// bstore.EventClaimStore implements it on PostgreSQL.
type EventClaims interface {
	// Claim takes consumer's claim on eventID. taken is false when the claim
	// was already held, and prior then describes it.
	Claim(ctx context.Context, consumer, eventID string) (taken bool, prior *bstore.EventClaim, err error)
	// Settle records that the act behind a claim has ended, with its error
	// and the error's class.
	Settle(ctx context.Context, consumer, eventID, class string, actErr error) error
	// Release drops a claim whose act never started.
	Release(ctx context.Context, consumer, eventID string) error
}

// claimTimeout bounds one claim-store call. A claim that cannot be taken in
// this time is an error, and the consumer leaves the event to be delivered
// again.
const claimTimeout = 10 * time.Second

// ClaimEvent takes consumer's claim on ev. It answers true when the caller may
// act: the claim was taken, or there is nothing to claim with (no claim store,
// or an event with no id), in which case the act runs as it would without
// claims. It answers false when an earlier delivery already holds the claim. An
// error means the claim could not be taken, and the caller should not act; a
// group handler returns it so the event is delivered again.
func ClaimEvent(ctx context.Context, claims EventClaims, consumer string, ev platev.Event) (bool, error) {
	if claims == nil || ev.ID == "" {
		return true, nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimTimeout)
	defer cancel()
	taken, prior, err := claims.Claim(ctx, consumer, ev.ID)
	if err != nil {
		return false, err
	}
	if taken {
		return true, nil
	}
	if prior != nil && !prior.Settled {
		// The earlier attempt took the claim and never recorded an end: it
		// stopped part way, most likely in a process that exited. Repeating
		// it could do twice what it had already done outside the platform,
		// so it is reported here and by the claim sweeper instead.
		slog.Warn("event claim: an earlier attempt stopped part way; not acting again",
			"consumer", consumer, "event_id", ev.ID, "event_type", ev.Type, "claimed_at", prior.ClaimedAt)
		return false, nil
	}
	slog.Debug("event claim: already acted on this event", "consumer", consumer, "event_id", ev.ID, "event_type", ev.Type)
	return false, nil
}

// SettleEvent records that the act behind consumer's claim on ev has ended.
// A settle that fails is logged: the act has happened, and the claim still
// keeps a later delivery from repeating it.
func SettleEvent(ctx context.Context, claims EventClaims, consumer string, ev platev.Event, actErr error) {
	if claims == nil || ev.ID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimTimeout)
	defer cancel()
	if err := claims.Settle(ctx, consumer, ev.ID, ErrorClass(actErr), actErr); err != nil {
		slog.Warn("event claim: could not record the end of an act", "consumer", consumer, "event_id", ev.ID, "error", err)
	}
}

// unclassifiedError is the class of an act error that carries none.
const unclassifiedError = "unclassified"

// classedError is an act's error with a short code for its kind.
type classedError struct {
	class string
	err   error
}

func (c classedError) Error() string { return c.err.Error() }
func (c classedError) Unwrap() error { return c.err }

// ClassError gives an act's error a class: a short fixed code such as
// "start_run" or "forge_delivery" that names the kind of failure. The claim
// keeps the error's full text in its row, and a log line carries only the
// class, because the text can hold a credential or an upstream body. A nil
// err stays nil.
func ClassError(class string, err error) error {
	if err == nil {
		return nil
	}
	return classedError{class: class, err: err}
}

// ErrorClass is the class ClassError gave err, "unclassified" for an error
// with none, and empty for nil.
func ErrorClass(err error) string {
	if err == nil {
		return ""
	}
	var c classedError
	if errors.As(err, &c) && c.class != "" {
		return c.class
	}
	return unclassifiedError
}

// ReleaseEvent drops consumer's claim on ev when the act never started, so a
// later delivery may act.
func ReleaseEvent(ctx context.Context, claims EventClaims, consumer string, ev platev.Event) {
	if claims == nil || ev.ID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimTimeout)
	defer cancel()
	if err := claims.Release(ctx, consumer, ev.ID); err != nil {
		slog.Warn("event claim: could not release a claim", "consumer", consumer, "event_id", ev.ID, "error", err)
	}
}

// ActOnce runs act at most once per consumer and event. It claims ev, runs
// act when the claim was taken, and settles the claim with act's error. acted
// reports whether act ran. claimErr is set only when the claim could not be
// taken, and act did not run then. Act's own error is kept on the claim.
func ActOnce(ctx context.Context, claims EventClaims, consumer string, ev platev.Event, act func() error) (acted bool, claimErr error) {
	ok, err := ClaimEvent(ctx, claims, consumer, ev)
	if err != nil || !ok {
		return false, err
	}
	SettleEvent(ctx, claims, consumer, ev, act())
	return true, nil
}

// EventClaimSweeperStore is the part of bstore.EventClaimStore the sweeper
// uses.
type EventClaimSweeperStore interface {
	TakeUnreported(ctx context.Context, stale time.Duration, limit int) ([]bstore.EventClaim, error)
	DeleteOlderThan(ctx context.Context, age time.Duration) (int64, error)
}

// EventClaimSweeper reports, once each, the claims whose act stopped part way
// and the ones whose act ended in an error, and removes claims old enough that
// their event has left the bus. Each report is a warning and a count in
// bowrain_event_claims_reported_total.
type EventClaimSweeper struct {
	store    EventClaimSweeperStore
	maxAge   time.Duration
	stale    time.Duration
	interval time.Duration
	done     chan struct{}
	closed   chan struct{}
}

// NewEventClaimSweeper starts a sweeper that runs every interval. A claim
// unsettled for longer than stale is reported; a claim older than maxAge is
// removed.
func NewEventClaimSweeper(store EventClaimSweeperStore, maxAge, stale, interval time.Duration) *EventClaimSweeper {
	w := &EventClaimSweeper{
		store: store, maxAge: maxAge, stale: stale, interval: interval,
		done: make(chan struct{}), closed: make(chan struct{}),
	}
	go w.loop()
	return w
}

// Close stops the sweeper.
func (w *EventClaimSweeper) Close() {
	if w == nil {
		return
	}
	close(w.done)
	<-w.closed
}

func (w *EventClaimSweeper) loop() {
	defer close(w.closed)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-w.done:
			return
		case <-ticker.C:
			w.Sweep(context.Background())
		}
	}
}

// claimReportLimit bounds how many claims one sweep reports. The rest are
// reported by the next sweep.
const claimReportLimit = 50

// Sweep reports the claims due for a report and prunes the old claims once.
func (w *EventClaimSweeper) Sweep(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	due, err := w.store.TakeUnreported(ctx, w.stale, claimReportLimit)
	if err != nil {
		slog.Warn("event claims: could not list the claims to report", "error", err)
	}
	for _, c := range due {
		if !c.Settled {
			observe.EventClaimsReportedTotal.WithLabelValues(c.Consumer, "stopped").Inc()
			slog.Warn("event claims: an act was claimed and never ended; it is not repeated",
				"consumer", c.Consumer, "event_id", c.EventID, "claimed_at", c.ClaimedAt)
			continue
		}
		observe.EventClaimsReportedTotal.WithLabelValues(c.Consumer, "failed").Inc()
		// The error's text can hold a credential or an upstream body, and
		// this line reaches the log sinks and the error tracker, so it
		// carries only the class. The text is in the claim's row.
		slog.Warn("event claims: an act ended in an error; it is not repeated; full error in event_claims",
			"consumer", c.Consumer, "event_id", c.EventID, "claimed_at", c.ClaimedAt,
			"error_class", c.ErrorClass)
	}
	n, err := w.store.DeleteOlderThan(ctx, w.maxAge)
	if err != nil {
		slog.Warn("event claims: prune failed", "error", err)
		return
	}
	if n > 0 {
		slog.Info("event claims: pruned old claims", "count", n)
	}
}
