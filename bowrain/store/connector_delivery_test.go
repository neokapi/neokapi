package store

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

func newTestConnectorDeliveryStore(t *testing.T) *ConnectorDeliveryStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	_, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	return NewConnectorDeliveryStore(db.DB)
}

// A delivery is recorded running, moves forward as its files are written,
// and ends done with what it did. Only its own workspace and connector read
// it.
func TestConnectorDeliveryStore_Lifecycle(t *testing.T) {
	s := newTestConnectorDeliveryStore(t)
	ctx := t.Context()

	require.NoError(t, s.Start(ctx, ConnectorDelivery{ID: "d1", WorkspaceID: "ws1", ConnectorID: "c1", Files: 141}))
	d, err := s.Get(ctx, "ws1", "c1", "d1")
	require.NoError(t, err)
	assert.Equal(t, DeliveryRunning, d.State)
	assert.Equal(t, 141, d.Files)
	assert.False(t, d.CreatedAt.IsZero())

	require.NoError(t, s.Progress(ctx, "d1", 60))
	d, err = s.Get(ctx, "ws1", "c1", "d1")
	require.NoError(t, err)
	assert.Equal(t, 60, d.Written)

	require.NoError(t, s.Finish(ctx, ConnectorDelivery{
		ID: "d1", State: DeliveryDone, Written: 141, Outcome: "updated", Commit: "c0ffee",
		PRNumber: 4352, PRURL: "https://github.com/acme/site/pull/4352",
	}))
	require.NoError(t, s.Progress(ctx, "d1", 10), "progress after the end changes nothing")
	d, err = s.Get(ctx, "ws1", "c1", "d1")
	require.NoError(t, err)
	assert.Equal(t, DeliveryDone, d.State)
	assert.Equal(t, 141, d.Written)
	assert.Equal(t, "updated", d.Outcome)
	assert.Equal(t, 4352, d.PRNumber)
	assert.False(t, d.Refused)

	_, err = s.Get(ctx, "ws2", "c1", "d1")
	require.ErrorIs(t, err, ErrConnectorDeliveryNotFound, "another workspace")
	_, err = s.Get(ctx, "ws1", "c2", "d1")
	require.ErrorIs(t, err, ErrConnectorDeliveryNotFound, "another connector")
}

// Starting a delivery drops the rows of deliveries that started more than a
// week ago.
func TestConnectorDeliveryStore_DropsOldRows(t *testing.T) {
	s := newTestConnectorDeliveryStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now.Add(-deliveryRetention - time.Minute) }
	require.NoError(t, s.Start(ctx, ConnectorDelivery{ID: "old", WorkspaceID: "ws1", ConnectorID: "c1", Files: 1}))
	s.now = func() time.Time { return now.Add(-deliveryRetention + time.Minute) }
	require.NoError(t, s.Start(ctx, ConnectorDelivery{ID: "recent", WorkspaceID: "ws1", ConnectorID: "c2", Files: 1}))

	s.now = func() time.Time { return now }
	require.NoError(t, s.Start(ctx, ConnectorDelivery{ID: "new", WorkspaceID: "ws1", ConnectorID: "c3", Files: 1}))
	_, err := s.Get(ctx, "ws1", "c1", "old")
	require.ErrorIs(t, err, ErrConnectorDeliveryNotFound)
	_, err = s.Get(ctx, "ws1", "c2", "recent")
	require.NoError(t, err)
}

// A connector runs one delivery at a time. A second start records nothing and
// names the running delivery; another connector, or the same one once the
// delivery ends, starts as usual.
func TestConnectorDeliveryStore_OneRunningPerConnector(t *testing.T) {
	s := newTestConnectorDeliveryStore(t)
	ctx := t.Context()

	require.NoError(t, s.Start(ctx, ConnectorDelivery{ID: "d1", WorkspaceID: "ws1", ConnectorID: "c1", Files: 1}))
	err := s.Start(ctx, ConnectorDelivery{ID: "d2", WorkspaceID: "ws1", ConnectorID: "c1", Files: 1})
	running, ok := errors.AsType[*DeliveryRunningError](err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, "d1", running.ID)
	_, err = s.Get(ctx, "ws1", "c1", "d2")
	require.ErrorIs(t, err, ErrConnectorDeliveryNotFound, "the refused start records nothing")

	require.NoError(t, s.Start(ctx, ConnectorDelivery{ID: "d3", WorkspaceID: "ws1", ConnectorID: "c2", Files: 1}))
	require.NoError(t, s.Start(ctx, ConnectorDelivery{ID: "d4", WorkspaceID: "ws2", ConnectorID: "c1", Files: 1}))

	require.NoError(t, s.Finish(ctx, ConnectorDelivery{ID: "d1", State: DeliveryDone, Outcome: "updated"}))
	require.NoError(t, s.Start(ctx, ConnectorDelivery{ID: "d5", WorkspaceID: "ws1", ConnectorID: "c1", Files: 1}))
}

// A running delivery with no progress for DeliveryStale was on a server that
// stopped. The next start records it failed and runs.
func TestConnectorDeliveryStore_AbandonedRunDoesNotHoldTheConnector(t *testing.T) {
	s := newTestConnectorDeliveryStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now.Add(-DeliveryStale - time.Second) }
	require.NoError(t, s.Start(ctx, ConnectorDelivery{ID: "lost", WorkspaceID: "ws1", ConnectorID: "c1", Files: 1}))

	s.now = func() time.Time { return now }
	require.NoError(t, s.Start(ctx, ConnectorDelivery{ID: "next", WorkspaceID: "ws1", ConnectorID: "c1", Files: 1}))
	lost, err := s.Get(ctx, "ws1", "c1", "lost")
	require.NoError(t, err)
	assert.Equal(t, DeliveryFailed, lost.State)
	assert.Equal(t, DeliveryAbandoned, lost.Error)
}
