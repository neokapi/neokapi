package sqlitestore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// TallyGoverningBases counts approvals per item, variant and governing
// fingerprint, over the translatable blocks the store holds.
func TestTallyGoverningBases_SQLite(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	var blocks []*model.Block
	for _, id := range []string{"a", "b", "c", "d"} {
		b := &model.Block{ID: id, Translatable: true}
		b.SetSourceText("Source " + id)
		blocks = append(blocks, b)
	}
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", blocks))
	decide := func(unit, fingerprint, review string) venue.UnitDecision {
		return venue.UnitDecision{
			ItemName: "en.json", Unit: unit, Variant: "nb",
			Status: string(model.TargetStatusEstablished), ReviewState: review,
			GoverningFingerprint: fingerprint, Updated: "2026-12-06T10:00:00Z",
		}
	}
	_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{
		decide("a", "F", venue.ReviewStateApproved),
		decide("b", "F", venue.ReviewStateApproved),
		decide("c", "", venue.ReviewStateApproved),
		decide("d", "F", venue.ReviewStateRejected),
		decide("absent", "F", venue.ReviewStateApproved),
	})
	require.NoError(t, err)

	got, err := s.TallyGoverningBases(ctx, p.ID, "main")
	require.NoError(t, err)
	assert.Equal(t, []platstore.GoverningBasisTally{
		{ItemName: "en.json", Variant: "nb", Fingerprint: "", Approvals: 1},
		{ItemName: "en.json", Variant: "nb", Fingerprint: "F", Approvals: 2},
	}, got, "a rejection and a unit with no block are not counted")
}
