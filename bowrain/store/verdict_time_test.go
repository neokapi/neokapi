package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// verdictOf is the stored record of unit "a" and the time of its verdict.
func verdictOf(t *testing.T, s *PostgresStore, projectID string) (venue.UnitDecision, time.Time) {
	t.Helper()
	d, err := s.GetUnitDecision(t.Context(), projectID, "main", "en.json", "a", "nb")
	require.NoError(t, err)
	require.NotNil(t, d)
	at, err := time.Parse(time.RFC3339Nano, d.VerdictAt)
	require.NoError(t, err)
	return *d, at
}

// A verdict carried from a review given before main's own verdict leaves main's
// record; one given after it replaces the record, whatever was written on the
// record since, and is stamped with the time it was given.
func TestCarryDecisions_OrdersByTheTimeEachVerdictWasGiven(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", []*model.Block{
		blockWithTarget("a", "a", "A", model.TargetStatusTranslated),
	}))
	rejection := ledgerRecord("a", venue.ReviewStateRejected, "2026-12-01T10:00:00Z")
	rejection.Revision = "r1"
	_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{rejection})
	require.NoError(t, err)
	_, given := verdictOf(t, s, p.ID)

	approval := ledgerRecord("a", venue.ReviewStateApproved, "2026-12-01T09:00:00Z")
	approval.Revision = "r1"
	approval.Status = string(model.TargetStatusEstablished)
	key := platstore.DecisionKey{Item: "en.json", Unit: "a", Variant: "nb"}

	n, stands, err := s.CarryDecisions(ctx, p.ID, "main", []platstore.CarriedDecision{{Decision: approval, ReviewedAt: given.Add(-time.Minute)}})
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Equal(t, []platstore.DecisionKey{key}, stands)

	// A note on the rejection is written after the review below was given,
	// and leaves the rejection's time as it was.
	reviewed := given.Add(time.Microsecond)
	noted := rejection
	noted.Note, noted.Updated = "see the style guide", "2026-12-02T10:00:00Z"
	_, err = s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{noted})
	require.NoError(t, err)
	_, still := verdictOf(t, s, p.ID)
	require.True(t, still.Equal(given))

	approval.Updated = "2026-12-03T10:00:00Z"
	n, stands, err = s.CarryDecisions(ctx, p.ID, "main", []platstore.CarriedDecision{{Decision: approval, ReviewedAt: reviewed}})
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Empty(t, stands)
	got, at := verdictOf(t, s, p.ID)
	assert.Equal(t, venue.ReviewStateApproved, got.ReviewState)
	assert.True(t, at.Equal(reviewed), "the carried verdict keeps the time it was given")
}
