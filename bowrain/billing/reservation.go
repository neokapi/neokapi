package billing

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/resilience"
)

// CreditOutcome is the result of a request to reserve credits.
type CreditOutcome int

const (
	// CreditsReserved: the credits are reserved.
	CreditsReserved CreditOutcome = iota
	// CreditsHeld: the workspace has credits, but other work has reserved all of
	// them. They are free again when that work is charged or stops.
	CreditsHeld
	// CreditsUsedUp: the workspace has no credits left.
	CreditsUsedUp
)

// CreditReserver reserves credits before AI work spends them. Work is charged when
// its tokens are known, so CheckCredits alone lets several jobs start on the same
// last credits. *PgBillingStore implements it.
type CreditReserver interface {
	// ReserveCredits reserves credits for holder, which is a job or a run. A holder
	// has one reservation at a time, and a new one replaces it. The last piece of
	// work may reserve more than is left, so a workspace can spend its last credits.
	// It goes below zero by less than one piece while no piece uses more than it
	// reserved. A workspace without any allocation is not limited: the id is 0 and
	// nothing is reserved.
	ReserveCredits(ctx context.Context, workspaceID, holder string, credits int64) (id int64, outcome CreditOutcome, err error)
	// RenewCredits lets a reservation count for creditReservationTTL from now, and
	// ReleaseCredits ends it. An id that does not exist is no error.
	RenewCredits(ctx context.Context, id int64) error
	ReleaseCredits(ctx context.Context, id int64) error
}

// creditReservationTTL is how long a reservation counts when its worker stops before
// it is released. Work that runs renews its reservation every creditReservationRenew.
const (
	creditReservationTTL   = time.Minute
	creditReservationRenew = 20 * time.Second
)

// ReserveCredits implements CreditReserver. An advisory lock of the workspace puts
// its requests one after the other, and the clock is the one of the database.
func (s *PgBillingStore) ReserveCredits(ctx context.Context, workspaceID, holder string, credits int64) (int64, CreditOutcome, error) {
	if _, err := s.monthCredits(ctx, workspaceID); err != nil {
		return 0, CreditsUsedUp, fmt.Errorf("reserve credits: %w", err)
	}
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, CreditsUsedUp, fmt.Errorf("reserve credits: begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback is a no-op after commit

	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('credits:' || $1, 0))`, workspaceID); err != nil {
		return 0, CreditsUsedUp, fmt.Errorf("reserve credits: lock: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM credit_reservations WHERE workspace_id = $1 AND (expires_at <= NOW() OR holder = $2)`,
		workspaceID, holder); err != nil {
		return 0, CreditsUsedUp, fmt.Errorf("reserve credits: remove old ones: %w", err)
	}
	var buckets int
	var balance, reserved int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(credits_total - credits_used), 0),
		        (SELECT COALESCE(SUM(credits), 0) FROM credit_reservations WHERE workspace_id = $1)
		   FROM credit_allocations
		  WHERE workspace_id = $1
		    AND (source IN ('trial', 'purchased') OR (source = 'plan' AND week_start = $2 AND week_end = $3))`,
		workspaceID, MonthStart(now), MonthEnd(now)).Scan(&buckets, &balance, &reserved); err != nil {
		return 0, CreditsUsedUp, fmt.Errorf("reserve credits: read the balance: %w", err)
	}

	var id int64
	outcome := CreditsReserved
	switch {
	case buckets == 0:
	case balance <= 0:
		outcome = CreditsUsedUp
	case balance <= reserved:
		outcome = CreditsHeld
	default:
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO credit_reservations (workspace_id, holder, credits, expires_at)
			 VALUES ($1, $2, $3, NOW() + make_interval(secs => $4)) RETURNING id`,
			workspaceID, holder, credits, creditReservationTTL.Seconds()).Scan(&id); err != nil {
			return 0, CreditsUsedUp, fmt.Errorf("reserve credits: insert: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, CreditsUsedUp, fmt.Errorf("reserve credits: commit: %w", err)
	}
	return id, outcome, nil
}

// RenewCredits implements CreditReserver.
func (s *PgBillingStore) RenewCredits(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE credit_reservations SET expires_at = NOW() + make_interval(secs => $2) WHERE id = $1`,
		id, creditReservationTTL.Seconds()); err != nil {
		return fmt.Errorf("renew credits: %w", err)
	}
	return nil
}

// ReleaseCredits implements CreditReserver.
func (s *PgBillingStore) ReleaseCredits(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM credit_reservations WHERE id = $1`, id); err != nil {
		return fmt.Errorf("release credits: %w", err)
	}
	return nil
}

// CreditReservation is the credits that one piece of work has reserved. A nil
// reservation is work that has none, such as work on the workspace's own AI key.
type CreditReservation struct {
	store CreditReserver
	id    int64
	// stop ends the renewals. It is nil after the release.
	stop context.CancelFunc
}

// newCreditReservation renews the reservation until it is released or ctx ends.
func newCreditReservation(ctx context.Context, store CreditReserver, id int64) *CreditReservation {
	ctx, stop := context.WithCancel(ctx)
	go func() {
		for waitFor(ctx, creditReservationRenew) == nil {
			if err := store.RenewCredits(ctx, id); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "billing: renew reserved credits", "error", err)
			}
		}
	}()
	return &CreditReservation{store: store, id: id, stop: stop}
}

// Release ends the reservation. Charge the work first, so its credits are counted at
// every moment. A failure is logged, and the reservation then ends by itself
// (creditReservationTTL).
func (r *CreditReservation) Release(ctx context.Context) {
	if r == nil || r.stop == nil {
		return
	}
	r.stop()
	r.stop = nil
	if err := r.store.ReleaseCredits(context.WithoutCancel(ctx), r.id); err != nil {
		slog.WarnContext(ctx, "billing: release reserved credits", "error", err)
	}
}

// creditsHeldPoll is how often work asks again while other work has reserved all
// credits of the workspace, and creditsHeldWait is how long it waits.
const (
	creditsHeldPoll = 2 * time.Second
	creditsHeldWait = 5 * time.Minute
)

// ReserveTokens reserves the credits for work that is expected to use this many
// tokens. holder is the job or the run. The caller charges the work with
// DeductTokens and then releases the reservation.
//
// It returns resilience.ErrNeedsCredits when the workspace has no credits left. While
// other work has reserved the rest, it waits, and returns the same error when that
// takes too long. A balance that cannot be read is logged and lets the work go on, as
// every other check of the credits does.
func (h *UsageHooks) ReserveTokens(ctx context.Context, workspaceID, holder string, tokens int) (*CreditReservation, error) {
	if h == nil || h.Store == nil || workspaceID == "" {
		return nil, nil
	}
	reserver, ok := h.Store.(CreditReserver)
	if !ok {
		if left, err := h.Store.CheckCredits(ctx, workspaceID); err == nil && left <= 0 {
			return nil, resilience.ErrNeedsCredits
		}
		return nil, nil
	}
	deadline := time.Now().Add(creditsHeldWait)
	for {
		id, outcome, err := reserver.ReserveCredits(ctx, workspaceID, holder, TokensToCredits(tokens))
		switch {
		case err != nil && ctx.Err() != nil:
			return nil, ctx.Err()
		case err != nil:
			slog.WarnContext(ctx, "billing: credits could not be reserved, and the work goes on without",
				"workspace", workspaceID, "holder", holder, "error", err)
			return nil, nil
		case outcome == CreditsReserved && id == 0:
			return nil, nil
		case outcome == CreditsReserved:
			return newCreditReservation(ctx, reserver, id), nil
		case outcome == CreditsUsedUp || time.Now().After(deadline):
			return nil, resilience.ErrNeedsCredits
		}
		if err := waitFor(ctx, creditsHeldPoll); err != nil {
			return nil, err
		}
	}
}

// HasCredits reports whether the workspace has credits left. A server without billing,
// and a balance that cannot be read, count as yes.
func (h *UsageHooks) HasCredits(ctx context.Context, workspaceID string) bool {
	if h == nil || h.Store == nil || workspaceID == "" {
		return true
	}
	left, err := h.Store.CheckCredits(ctx, workspaceID)
	return err != nil || left > 0
}

// waitFor waits for d, or returns the error of a context that ends before.
func waitFor(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
