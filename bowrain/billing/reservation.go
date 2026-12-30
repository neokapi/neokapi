package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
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
	// CreditsTooFew: the work needs more than the workspace has, and is larger than
	// ReserveWithin allows.
	CreditsTooFew
)

// MaxPastBalance is how far a large piece of work may take a workspace below zero: a
// flow over a file and language, or the direct translation of a file. The size of
// such work is an estimate, so a workspace can still use its last credits.
const MaxPastBalance int64 = 50_000

// CreditReserver reserves credits before AI work spends them. Work is charged when
// its tokens are known, so CheckCredits alone lets several jobs start on the same
// last credits. *PgBillingStore implements it.
type CreditReserver interface {
	// ReserveCredits reserves credits for holder, which is a job or a run. A holder
	// has one reservation at a time, and a new one replaces it. The last piece of
	// work may reserve more than is left, so a workspace can spend its last credits.
	// It goes below zero by less than one piece while no piece uses more than it
	// reserved. A workspace without any allocation is not limited, unless it is in a
	// trial with a monthly limit (LimitTrials): the id is 0 and nothing is reserved.
	ReserveCredits(ctx context.Context, workspaceID, holder string, credits int64) (id int64, outcome CreditOutcome, err error)
	// ReserveWithin is ReserveCredits for a large piece of work. It reserves only when
	// the work takes the workspace at most past credits below zero, together with all
	// that is reserved. left is the credits that are neither used nor reserved by other
	// work, and with CreditsTooFew it is the balance.
	ReserveWithin(ctx context.Context, workspaceID, holder string, credits, past int64) (id, left int64, outcome CreditOutcome, err error)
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

// ReserveCredits implements CreditReserver.
func (s *PgBillingStore) ReserveCredits(ctx context.Context, workspaceID, holder string, credits int64) (int64, CreditOutcome, error) {
	id, _, outcome, err := s.reserve(ctx, workspaceID, holder, credits, math.MaxInt64)
	return id, outcome, err
}

// ReserveWithin implements CreditReserver.
func (s *PgBillingStore) ReserveWithin(ctx context.Context, workspaceID, holder string, credits, past int64) (int64, int64, CreditOutcome, error) {
	return s.reserve(ctx, workspaceID, holder, credits, past)
}

// reserve is ReserveWithin. An advisory lock of the workspace puts its requests one
// after the other, and the clock is the one of the database.
func (s *PgBillingStore) reserve(ctx context.Context, workspaceID, holder string, credits, past int64) (id, left int64, outcome CreditOutcome, err error) {
	fail := func(what string, err error) (int64, int64, CreditOutcome, error) {
		return 0, 0, CreditsUsedUp, fmt.Errorf("reserve credits: %s: %w", what, err)
	}
	plan, err := s.planCredits(ctx, workspaceID)
	if err != nil {
		return fail("the credits of the plan", err)
	}
	trialLeft, trialLimited := s.trialLeft(ctx, workspaceID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail("begin", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback is a no-op after commit

	if err := lockCredits(ctx, tx, workspaceID); err != nil {
		return fail("lock", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM credit_reservations WHERE workspace_id = $1 AND (expires_at <= NOW() OR holder = $2)`,
		workspaceID, holder); err != nil {
		return fail("remove old ones", err)
	}
	var buckets int
	var balance, reserved int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(credits_total - credits_used), 0),
		        (SELECT COALESCE(SUM(credits), 0) FROM credit_reservations WHERE workspace_id = $1)
		   FROM credit_allocations
		  WHERE workspace_id = $1
		    AND (source IN ('trial', 'purchased') OR id = $2)`,
		workspaceID, plan.rowID()).Scan(&buckets, &balance, &reserved); err != nil {
		return fail("read the balance", err)
	}

	if trialLimited && (buckets == 0 || trialLeft < balance) {
		if trialLeft <= 0 {
			slog.WarnContext(ctx, "billing: a trial has used its monthly limit, and its credits were not charged for all of it",
				"workspace", workspaceID, "holder", holder, "credits", balance)
		}
		balance = trialLeft
	}
	left = balance - reserved
	outcome = CreditsReserved
	switch {
	case buckets == 0 && !trialLimited:
	case balance <= 0:
		outcome = CreditsUsedUp
	case credits-past > balance:
		outcome, left = CreditsTooFew, balance
	case left <= 0 || credits-past > left:
		outcome = CreditsHeld
	default:
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO credit_reservations (workspace_id, holder, credits, expires_at)
			 VALUES ($1, $2, $3, NOW() + make_interval(secs => $4)) RETURNING id`,
			workspaceID, holder, credits, creditReservationTTL.Seconds()).Scan(&id); err != nil {
			return fail("insert", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fail("commit", err)
	}
	return id, left, outcome, nil
}

// lockCredits puts the transactions that reserve or take back credits of a workspace one
// after the other.
func lockCredits(ctx context.Context, tx *sql.Tx, workspaceID string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('credits:' || $1, 0))`, workspaceID)
	return err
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
	// mayUse is what MayUse returns.
	mayUse int64
	// stop ends the renewals. It is nil after the release.
	stop context.CancelFunc
}

// MayUse is how many credits the work of ReserveWork may use before it has to stop:
// what was left, and MaxPastBalance. Zero is no limit.
func (r *CreditReservation) MayUse() int64 {
	if r == nil {
		return 0
	}
	return r.mayUse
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
	r, err := h.reserve(ctx, workspaceID, holder, creditsHeldWait, func(store CreditReserver) (int64, CreditOutcome, error) {
		return store.ReserveCredits(ctx, workspaceID, holder, TokensToCredits(tokens))
	})
	if errors.Is(err, ErrCreditsInUse) {
		return nil, resilience.ErrNeedsCredits
	}
	return r, err
}

// ErrCreditsInUse stops large work while other work has reserved the credits it needs.
var ErrCreditsInUse = refusal.New("other work is using the last AI credits of this workspace; try again when it is finished")

// TooFewCreditsError stops large work that needs more credits than the workspace has.
type TooFewCreditsError struct {
	// Needed is the estimate for the work, and Left is what the workspace has.
	Needed, Left int64
}

func (e *TooFewCreditsError) Error() string {
	return fmt.Sprintf("this needs about %s AI credits, and the workspace has %s left", inThousands(e.Needed), inThousands(e.Left))
}

// inThousands writes n with a comma between groups of three digits.
func inThousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// ReserveWork is ReserveTokens for a large piece of work that is charged when it
// ends. The work does not start when it would take the workspace more than
// MaxPastBalance below zero (TooFewCreditsError). It stops when it has used
// CreditReservation.MayUse, because tokens is an estimate. While other work has
// reserved what is missing, it waits for wait, and then returns ErrCreditsInUse.
func (h *UsageHooks) ReserveWork(ctx context.Context, workspaceID, holder string, tokens int, wait time.Duration) (*CreditReservation, error) {
	credits := TokensToCredits(tokens)
	var left int64
	r, err := h.reserve(ctx, workspaceID, holder, wait, func(store CreditReserver) (id int64, outcome CreditOutcome, err error) {
		id, left, outcome, err = store.ReserveWithin(ctx, workspaceID, holder, credits, MaxPastBalance)
		return id, outcome, err
	})
	if errors.Is(err, errTooFewCredits) {
		return nil, refusal.From(&TooFewCreditsError{Needed: (credits + 999) / 1000 * 1000, Left: left})
	}
	if r != nil {
		r.mayUse = left + MaxPastBalance
	}
	return r, err
}

var errTooFewCredits = errors.New("too few credits")

// reserve asks the store until it has an answer, for at most wait while other work has
// reserved the credits.
func (h *UsageHooks) reserve(ctx context.Context, workspaceID, holder string, wait time.Duration, ask func(CreditReserver) (id int64, outcome CreditOutcome, err error)) (*CreditReservation, error) {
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
	deadline := time.Now().Add(wait)
	for {
		id, outcome, err := ask(reserver)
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
		case outcome == CreditsUsedUp:
			return nil, resilience.ErrNeedsCredits
		case outcome == CreditsTooFew:
			return nil, errTooFewCredits
		case time.Now().After(deadline):
			return nil, ErrCreditsInUse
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
