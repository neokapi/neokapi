package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// The reads behind the marks of a passage answer for the blocks they name, in
// the item, the stream and the variant they name, and for nothing else.
func TestBlockRecords_AnswerForTheBlocksTheyName(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "a.json", []*model.Block{
		blockWithTarget("one", "one", "Un", model.TargetStatusTranslated),
		blockWithTarget("two", "two", "Deux", model.TargetStatusTranslated),
	}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "b.json", []*model.Block{
		blockWithTarget("one", "one", "Un", model.TargetStatusTranslated),
	}))

	record := func(item, unit, at string) venue.UnitDecision {
		r := ledgerRecord(unit, venue.ReviewStateApproved, at)
		r.ItemName = item
		return r
	}
	_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{
		record("a.json", "one", "2026-12-01T10:00:00Z"), record("a.json", "two", "2026-12-02T10:00:00Z"),
		record("b.json", "one", "2026-12-03T10:00:00Z"),
	})
	require.NoError(t, err)
	variant := record("a.json", "one", "").Variant

	got, err := s.DecisionsOn(ctx, p.ID, "main", "a.json", []string{"one", "gone"}, []string{variant, "sv"})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "2026-12-01T10:00:00Z", got[0].DecidedAt)
	got, err = s.DecisionsOn(ctx, p.ID, "main", "a.json", []string{"one"}, []string{"sv"})
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = s.DecisionsOn(ctx, p.ID, "main", "a.json", nil, []string{variant})
	require.NoError(t, err)
	assert.Empty(t, got, "no units is no question, and not every unit of the item")

	stored, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main", ItemName: "a.json", Order: platstore.BlockOrderDocument})
	require.NoError(t, err)
	require.Len(t, stored, 2)
	one, two := stored[0].Block, stored[1].Block
	one.SetTargetText(model.LocaleID(variant), "Un de plus")
	require.NoError(t, s.StoreBlocks(ctx, p.ID, "main", []*model.Block{one}))

	latest, err := s.LatestContentChanges(ctx, p.ID, "main", []string{one.ID, "gone"}, variant)
	require.NoError(t, err)
	require.Len(t, latest, 1)
	assert.Equal(t, HistoryTargetModified, latest[one.ID].ChangeType, "the newest of its changes")
	assert.NotContains(t, latest, two.ID)

	history, err := s.EditionHistory(ctx, p.ID, "main", one.ID, variant, 1)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, history[0].Seq, latest[one.ID].Seq, "the entry the block's own history starts with")

	none, err := s.LatestContentChanges(ctx, p.ID, "main", []string{one.ID}, "sv")
	require.NoError(t, err)
	assert.Empty(t, none)
}
