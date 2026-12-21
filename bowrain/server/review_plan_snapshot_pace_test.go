package server

import (
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A background compute runs within its lease: one that cannot finish in time
// is cancelled and stores nothing, and the snapshot stays changed.
func TestPlanSnapshot_ComputeIsBoundedByItsLease(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := containerProject(t, s, wsID)
	cfg := testPlanSnapshotConfig
	cfg.poll = 0
	r := startTestPlanSnapshotsWith(t, s, cfg)
	readPlan(t, s, wsID, projID)
	require.EqualValues(t, 1, r.computes.Load())

	// The passes below run on this goroutine, so the refresh reads the
	// shortened lease with no other reader.
	r.cfg.lease = time.Nanosecond
	r.touch([]string{projID}, nil)
	deadline := time.Now().Add(3 * cfg.quiet)
	for time.Now().Before(deadline) {
		r.poll(t.Context())
		time.Sleep(cfg.quiet / 4)
	}
	assert.EqualValues(t, 1, r.computes.Load(), "a compute past its lease stores nothing")
	row := planSnapshotRow(t, s, projID)
	require.NotNil(t, row)
	assert.True(t, row.Changed, "the change waits for a compute that finishes")
}

// A snapshot is held for spacing times its last compute's duration, so a
// project that keeps changing is not counted back to back.
//
// The hold is stored as a time on the database's clock, and the claims that
// honour it compare against the same clock, so the test reads its times from
// the database too. A time taken in the test after the request that stored
// the hold starts later than the hold does, by however long the rest of the
// request took.
func TestPlanSnapshot_SlowComputeHoldsTheNextOne(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := containerProject(t, s, wsID)
	cfg := testPlanSnapshotConfig
	cfg.poll = 0
	cfg.spacing = 1
	// Each reading of the clock moves it on, so every compute appears to
	// take a fixed time whatever the machine: three readings, two steps.
	const step = 400 * time.Millisecond
	var ticks atomic.Int64
	base := time.Now()
	cfg.clock = func() time.Time { return base.Add(time.Duration(ticks.Add(1)) * step) }
	r := startTestPlanSnapshotsWith(t, s, cfg)
	assert.Equal(t, 2*step, r.pauseAfter(2*step))

	pg, ok := s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	db := pg.SQLDB()
	dbNow := func() time.Time {
		var now time.Time
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT clock_timestamp()`).Scan(&now))
		return now
	}
	claimed := func() (claimedAt, heldUntil time.Time) {
		var until sql.NullTime
		require.NoError(t, db.QueryRowContext(t.Context(),
			`SELECT claimed_at, lease_until FROM review_plan_snapshots WHERE project_id = $1 AND stream = $2`,
			projID, reviewInboxStream).Scan(&claimedAt, &until))
		require.True(t, until.Valid, "a compute that took time holds the snapshot")
		return claimedAt, until.Time
	}

	readPlan(t, s, wsID, projID)
	require.EqualValues(t, 1, r.computes.Load())
	firstClaim, heldUntil := claimed()
	assert.GreaterOrEqual(t, heldUntil.Sub(firstClaim), 2*step, "held for the compute's duration from when it was stored")

	r.touch([]string{projID}, nil)
	polledWhileHeld := 0
	for {
		r.poll(t.Context())
		if !dbNow().Before(heldUntil) {
			break
		}
		polledWhileHeld++
		require.EqualValues(t, 1, r.computes.Load(), "the change waits while the snapshot is held")
		time.Sleep(cfg.quiet / 4)
	}
	require.Positive(t, polledWhileHeld, "a pass ran while the snapshot was held")

	require.Eventually(t, func() bool {
		r.poll(t.Context())
		return r.computes.Load() == 2
	}, 10*time.Second, cfg.quiet/4, "the change is counted once the hold passes")
	secondClaim, _ := claimed()
	assert.False(t, secondClaim.Before(heldUntil), "the second compute is claimed once the hold has passed")
}

func TestPlanSnapshot_PauseAfter(t *testing.T) {
	r := &planSnapshotRefresher{cfg: planSnapshotConfig{spacing: 4, maxAge: time.Minute}}
	assert.Zero(t, r.pauseAfter(0))
	assert.Equal(t, 2*time.Second, r.pauseAfter(500*time.Millisecond))
	assert.Equal(t, time.Minute, r.pauseAfter(time.Hour), "capped at maxAge")
	r.cfg.spacing = 0
	assert.Zero(t, r.pauseAfter(time.Second), "zero spacing holds nothing")
}
