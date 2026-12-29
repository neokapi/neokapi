package billing

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

func reservationStore(t *testing.T, workspaceID string, credits int64) *PgBillingStore {
	t.Helper()
	store, err := NewPgBillingStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	_, err = store.GrantTrialCredits(t.Context(), workspaceID, credits)
	require.NoError(t, err)
	return store
}

func reservations(t *testing.T, s *PgBillingStore) (n int) {
	t.Helper()
	require.NoError(t, s.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM credit_reservations`).Scan(&n))
	return n
}

// Twenty jobs that start at the same moment do not all start on the same credits.
func TestReserveCredits_JobsAtOnceShareTheBalance(t *testing.T) {
	ctx := t.Context()
	store := reservationStore(t, "ws", 10_000)

	var reserved, held atomic.Int32
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			_, outcome, err := store.ReserveCredits(ctx, "ws", string(rune('a'+i)), 3_000)
			if err != nil {
				t.Errorf("reserve: %v", err) // require cannot stop the test from this goroutine
			}
			switch outcome {
			case CreditsReserved:
				reserved.Add(1)
			case CreditsHeld:
				held.Add(1)
			}
		})
	}
	wg.Wait()
	assert.EqualValues(t, 4, reserved.Load(), "9,000 are reserved by three, and the fourth starts on the last 1,000")
	assert.EqualValues(t, 16, held.Load())

	_, outcome, err := store.ReserveCredits(ctx, "other", "job", 3_000)
	require.NoError(t, err)
	assert.Equal(t, CreditsReserved, outcome, "a workspace without an allocation is not limited")
}

func TestReserveCredits_FreeAgainAfterTheCharge(t *testing.T) {
	ctx := t.Context()
	store := reservationStore(t, "ws", 1_000)

	id, outcome, err := store.ReserveCredits(ctx, "ws", "job-1", 1_000)
	require.NoError(t, err)
	require.Equal(t, CreditsReserved, outcome)
	_, outcome, err = store.ReserveCredits(ctx, "ws", "job-2", 1_000)
	require.NoError(t, err)
	assert.Equal(t, CreditsHeld, outcome, "nothing is spent, and job-1 has reserved all of it")

	require.NoError(t, store.DeductCredits(ctx, "ws", 400, "ai_translation", "job-1:a"))
	require.NoError(t, store.ReleaseCredits(ctx, id))
	id, outcome, err = store.ReserveCredits(ctx, "ws", "job-2", 1_000)
	require.NoError(t, err)
	assert.Equal(t, CreditsReserved, outcome, "600 are left")

	require.NoError(t, store.DeductCredits(ctx, "ws", 900, "ai_translation", "job-2:a"))
	require.NoError(t, store.ReleaseCredits(ctx, id))
	_, outcome, err = store.ReserveCredits(ctx, "ws", "job-1", 1_000)
	require.NoError(t, err)
	assert.Equal(t, CreditsUsedUp, outcome)
	left, err := store.CheckCredits(ctx, "ws")
	require.NoError(t, err)
	assert.EqualValues(t, -300, left, "less than one piece of work below zero")
}

// A worker that dies between the reservation and the charge leaves a reservation. The
// job replaces it when it runs again, and it ends by itself when the job never does.
func TestReserveCredits_OfAWorkerThatDied(t *testing.T) {
	ctx := t.Context()
	store := reservationStore(t, "ws", 1_000)
	reserve := func(holder string) CreditOutcome {
		_, outcome, err := store.ReserveCredits(ctx, "ws", holder, 1_000)
		require.NoError(t, err)
		return outcome
	}

	require.Equal(t, CreditsReserved, reserve("job-1"))
	assert.Equal(t, CreditsReserved, reserve("job-1"), "the job runs again")
	assert.Equal(t, 1, reservations(t, store))
	assert.Equal(t, CreditsHeld, reserve("job-2"))

	expire := func() {
		_, err := store.db.ExecContext(ctx, `UPDATE credit_reservations SET expires_at = NOW() - INTERVAL '1 second'`)
		require.NoError(t, err)
	}
	expire()
	var id int64
	require.NoError(t, store.db.QueryRowContext(ctx, `SELECT id FROM credit_reservations`).Scan(&id))
	require.NoError(t, store.RenewCredits(ctx, id))
	assert.Equal(t, CreditsHeld, reserve("job-2"), "a worker that lives keeps its reservation")
	expire()
	assert.Equal(t, CreditsReserved, reserve("job-2"))
	assert.Equal(t, 1, reservations(t, store))
	left, err := store.CheckCredits(ctx, "ws")
	require.NoError(t, err)
	assert.EqualValues(t, 1_000, left, "nothing was charged")
}

// A large piece of work starts only when it takes the workspace at most 50,000 credits
// below zero, together with all that other work has reserved.
func TestReserveWork_StaysNearTheBalance(t *testing.T) {
	ctx := t.Context()
	store := reservationStore(t, "ws", 100_000)
	hooks := &UsageHooks{Store: store}

	_, err := hooks.ReserveWork(ctx, "ws", "run-1", 150_001, 0)
	tooFew, ok := errors.AsType[*TooFewCreditsError](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, TooFewCreditsError{Needed: 151_000, Left: 100_000}, *tooFew)
	why, ok := refusal.Of(err)
	require.True(t, ok)
	assert.Equal(t, "this needs about 151,000 AI credits, and the workspace has 100,000 left", why.Error())
	assert.Zero(t, reservations(t, store))

	first, err := hooks.ReserveWork(ctx, "ws", "run-1", 90_000, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 150_000, first.MayUse())
	_, err = hooks.ReserveWork(ctx, "ws", "run-2", 60_001, 0)
	require.ErrorIs(t, err, ErrCreditsInUse, "10,000 are free, and 60,001 fit when run-1 is finished")
	second, err := hooks.ReserveWork(ctx, "ws", "run-2", 60_000, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 60_000, second.MayUse())
	_, err = hooks.ReserveWork(ctx, "ws", "run-3", 1, 0)
	require.ErrorIs(t, err, ErrCreditsInUse)
	second.Release(ctx)
	first.Release(ctx)

	require.NoError(t, store.DeductCredits(ctx, "ws", 100_000, "ai_flow_run", "run-1"))
	_, err = hooks.ReserveWork(ctx, "ws", "run-3", 1, 0)
	require.ErrorIs(t, err, resilience.ErrNeedsCredits)

	free, err := hooks.ReserveWork(ctx, "other", "run-4", 10_000_000, 0)
	require.NoError(t, err)
	assert.Nil(t, free, "a workspace without an allocation is not limited")
	assert.Zero(t, free.MayUse())
}

func TestReserveWork_WaitsAsLongAsItMay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hooks := &UsageHooks{Store: &reserverStub{outcomes: []CreditOutcome{CreditsHeld}}}
		start := time.Now()
		_, err := hooks.ReserveWork(t.Context(), "ws", "run", 10, 10*time.Second)
		require.ErrorIs(t, err, ErrCreditsInUse)
		assert.Less(t, time.Since(start), 10*time.Second+2*creditsHeldPoll)
	})
}

// reserverStub answers with these outcomes, one after the other, and then with the
// last one.
type reserverStub struct {
	BillingStore
	outcomes []CreditOutcome
	released int
	renewed  atomic.Int32
}

func (s *reserverStub) ReserveCredits(context.Context, string, string, int64) (int64, CreditOutcome, error) {
	outcome := s.outcomes[0]
	if len(s.outcomes) > 1 {
		s.outcomes = s.outcomes[1:]
	}
	return 7, outcome, nil
}

func (s *reserverStub) ReserveWithin(ctx context.Context, workspaceID, holder string, credits, _ int64) (int64, int64, CreditOutcome, error) {
	id, outcome, err := s.ReserveCredits(ctx, workspaceID, holder, credits)
	return id, 1_000, outcome, err
}

func (s *reserverStub) RenewCredits(context.Context, int64) error {
	s.renewed.Add(1)
	return nil
}

func (s *reserverStub) ReleaseCredits(context.Context, int64) error {
	s.released++
	return nil
}

func TestReserveTokens_WaitsForWorkThatRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &reserverStub{outcomes: []CreditOutcome{CreditsHeld, CreditsHeld, CreditsReserved}}
		start := time.Now()
		r, err := (&UsageHooks{Store: store}).ReserveTokens(t.Context(), "ws", "job", 10)
		require.NoError(t, err)
		assert.Equal(t, 2*creditsHeldPoll, time.Since(start))
		r.Release(t.Context())
		r.Release(t.Context())
		assert.Equal(t, 1, store.released)
	})
}

// Work that takes longer than a reservation counts renews it until the release.
func TestReserveTokens_LongWorkKeepsItsReservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &reserverStub{outcomes: []CreditOutcome{CreditsReserved}}
		r, err := (&UsageHooks{Store: store}).ReserveTokens(t.Context(), "ws", "job", 10)
		require.NoError(t, err)
		time.Sleep(10*creditReservationRenew + time.Second)
		assert.EqualValues(t, 10, store.renewed.Load())
		r.Release(t.Context())
		time.Sleep(creditReservationTTL)
		assert.EqualValues(t, 10, store.renewed.Load())
	})
	assert.Less(t, 2*creditReservationRenew, creditReservationTTL, "one renewal can fail")
}

func TestReserveTokens_StopsWithoutCredits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hooks := &UsageHooks{Store: &reserverStub{outcomes: []CreditOutcome{CreditsUsedUp}}}
		_, err := hooks.ReserveTokens(t.Context(), "ws", "job", 10)
		require.ErrorIs(t, err, resilience.ErrNeedsCredits)

		hooks.Store = &reserverStub{outcomes: []CreditOutcome{CreditsHeld}}
		start := time.Now()
		_, err = hooks.ReserveTokens(t.Context(), "ws", "job", 10)
		require.ErrorIs(t, err, resilience.ErrNeedsCredits)
		assert.Less(t, time.Since(start), creditsHeldWait+2*creditsHeldPoll)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err = hooks.ReserveTokens(ctx, "ws", "job", 10)
		require.ErrorIs(t, err, context.Canceled)
	})
}
