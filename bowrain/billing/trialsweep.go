package billing

import (
	"context"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/observe"
)

const (
	defaultTrialSweepInterval = time.Hour
	trialSweepBatch           = 100
)

// TrialSweepStore is the store surface the trial sweeper drives. PgBillingStore
// satisfies it. It is deliberately narrower than BillingStore: the sweeper needs
// exactly these operations, and keeping it separate means an in-memory BillingStore
// (self-hosted, tests) does not have to grow a trial-expiry implementation.
type TrialSweepStore interface {
	ExpireTrials(ctx context.Context, now time.Time, limit int) ([]ExpiredTrial, error)
	ForgetTrialCards(ctx context.Context, now time.Time) error
	RecordBillingEvent(ctx context.Context, event *BillingEvent) error
}

// TrialSweeper ends local trials that have run out. It also removes the cards that no
// longer count (ForgetTrialCards).
//
// Nothing else can end them: the trial needs no card, so there is no subscription
// in Stripe whose events would end it. While payment is closed the store returns no
// trial, because nobody could subscribe.
//
// A trial that converts needs no sweeping — the checkout webhook overwrites plan
// and status, and clears trial_ends_at, so the row no longer matches.
//
// ExpireTrials writes the plan cache of the workspace too, so the sweeper only has
// to record the event.
type TrialSweeper struct {
	store    TrialSweepStore
	interval time.Duration
}

// NewTrialSweeper builds a trial sweeper. A zero interval uses the default
// (hourly): the trial boundary is a day-scale deadline, so hourly precision is
// far finer than the product promises and costs one indexed query per hour.
func NewTrialSweeper(store TrialSweepStore, interval time.Duration) *TrialSweeper {
	if interval <= 0 {
		interval = defaultTrialSweepInterval
	}
	return &TrialSweeper{store: store, interval: interval}
}

// Run drives the sweep loop until ctx is cancelled, fitting the worker's
// errgroup. It returns ctx.Err() on cancellation, which the worker treats as a
// clean shutdown. A sweep that fails is logged and retried on the next tick —
// an expired trial staying up one more hour is not worth crashing the worker.
func (s *TrialSweeper) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	// Sweep once at startup so a worker that was down over a trial boundary
	// catches up immediately rather than one interval late.
	s.contain(ctx)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			s.contain(ctx)
		}
	}
}

// contain runs one sweep. One that panics is reported, and the next tick
// sweeps again.
func (s *TrialSweeper) contain(ctx context.Context) {
	_ = observe.Contain(ctx, "trial sweep", func() error {
		s.sweep(ctx)
		return nil
	})
}

// sweep ends one batch of trials.
func (s *TrialSweeper) sweep(ctx context.Context) {
	now := time.Now().UTC()
	if err := s.store.ForgetTrialCards(ctx, now); err != nil {
		slog.Warn("trial sweep: the old cards are still there", "error", err)
	}
	expired, err := s.store.ExpireTrials(ctx, now, trialSweepBatch)
	if err != nil {
		slog.Warn("trial sweep failed", "error", err)
		return
	}
	for _, e := range expired {
		// The trial has ended in the database. The billing event is audit only, and
		// a lost one changes nothing.
		if err := s.store.RecordBillingEvent(ctx, &BillingEvent{
			WorkspaceID: e.WorkspaceID,
			EventType:   "trial_expired",
			Detail:      "The trial ended. The workspace is read-only until its owner subscribes",
		}); err != nil {
			slog.Warn("trial sweep: failed to record event", "workspace", e.WorkspaceID, "error", err)
		}
		slog.Info("a trial ended and its workspace is read-only", "workspace", e.WorkspaceID)
	}
}
