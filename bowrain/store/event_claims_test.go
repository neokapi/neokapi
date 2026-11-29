package store

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

func newTestEventClaimStore(t *testing.T) *EventClaimStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	_, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	return NewEventClaimStore(db.DB)
}

// One consumer takes an event once. The second claim sees the first as it
// stands: unsettled while the act runs, then settled with the act's error.
func TestEventClaimStore_OneClaimPerConsumerAndEvent(t *testing.T) {
	s := newTestEventClaimStore(t)
	ctx := t.Context()

	taken, prior, err := s.Claim(ctx, "automations", "evt-1")
	require.NoError(t, err)
	assert.True(t, taken)
	assert.Nil(t, prior)

	taken, prior, err = s.Claim(ctx, "automations", "evt-1")
	require.NoError(t, err)
	assert.False(t, taken, "a redelivery does not take the claim again")
	require.NotNil(t, prior)
	assert.False(t, prior.Settled, "the act has not ended")

	require.NoError(t, s.Settle(ctx, "automations", "evt-1", errors.New("webhook returned 500")))
	_, prior, err = s.Claim(ctx, "automations", "evt-1")
	require.NoError(t, err)
	require.NotNil(t, prior)
	assert.True(t, prior.Settled)
	assert.Equal(t, "webhook returned 500", prior.Error)

	taken, _, err = s.Claim(ctx, "siem-exporter", "evt-1")
	require.NoError(t, err)
	assert.True(t, taken, "each consumer holds its own claim on an event")
}

// A claim whose act never started is released, and the next delivery takes
// it. A settled claim is not released.
func TestEventClaimStore_Release(t *testing.T) {
	s := newTestEventClaimStore(t)
	ctx := t.Context()

	_, _, err := s.Claim(ctx, "siem-exporter", "evt-1")
	require.NoError(t, err)
	require.NoError(t, s.Release(ctx, "siem-exporter", "evt-1"))
	taken, _, err := s.Claim(ctx, "siem-exporter", "evt-1")
	require.NoError(t, err)
	assert.True(t, taken)

	require.NoError(t, s.Settle(ctx, "siem-exporter", "evt-1", nil))
	require.NoError(t, s.Release(ctx, "siem-exporter", "evt-1"))
	taken, _, err = s.Claim(ctx, "siem-exporter", "evt-1")
	require.NoError(t, err)
	assert.False(t, taken, "an act that ended keeps its claim")
}

// Unsettled names the acts that stopped part way; DeleteOlderThan prunes by
// age.
func TestEventClaimStore_UnsettledAndPrune(t *testing.T) {
	s := newTestEventClaimStore(t)
	ctx := t.Context()

	for _, id := range []string{"evt-stopped", "evt-done"} {
		_, _, err := s.Claim(ctx, "forge-delivery", id)
		require.NoError(t, err)
	}
	require.NoError(t, s.Settle(ctx, "forge-delivery", "evt-done", nil))
	_, err := s.db.ExecContext(ctx, `UPDATE event_claims SET claimed_at = NOW() - INTERVAL '2 hours'`)
	require.NoError(t, err)

	stopped, err := s.Unsettled(ctx, time.Hour, 10)
	require.NoError(t, err)
	require.Len(t, stopped, 1)
	assert.Equal(t, "evt-stopped", stopped[0].EventID)
	assert.Equal(t, "forge-delivery", stopped[0].Consumer)

	n, err := s.DeleteOlderThan(ctx, 3*time.Hour)
	require.NoError(t, err)
	assert.Zero(t, n)
	n, err = s.DeleteOlderThan(ctx, time.Hour)
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
}
