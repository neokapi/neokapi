package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// foldedLedger is the decisions component a whole read of the ledger gives.
func foldedLedger(t *testing.T, s *PostgresStore, projectID string) string {
	t.Helper()
	all, err := s.ListUnitDecisions(t.Context(), projectID, "main")
	require.NoError(t, err)
	return venue.DecisionsComponent(all)
}

// TestDecisionsComponent_FollowsEveryWrite: the component the store keeps
// between reads is the one a whole read gives, after a create, an update, a
// retraction, a draft stamp and a removal, each answered by the next call.
func TestDecisionsComponent_FollowsEveryWrite(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", []*model.Block{
		blockWithTarget("a", "a", "A", model.TargetStatusTranslated),
		blockWithTarget("b", "b", "B", model.TargetStatusTranslated),
		blockWithTarget("c", "c", "C", model.TargetStatusTranslated),
	}))

	same := func(msg string) string {
		t.Helper()
		got, err := s.DecisionsComponent(ctx, p.ID, "main")
		require.NoError(t, err)
		require.Equal(t, foldedLedger(t, s, p.ID), got, msg)
		return got
	}

	empty := same("an empty ledger")
	assert.Empty(t, empty)

	_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{
		ledgerRecord("a", venue.ReviewStateApproved, "2026-12-01T10:00:00Z"),
		ledgerRecord("b", venue.ReviewStateApproved, "2026-12-01T10:00:00Z"),
	})
	require.NoError(t, err)
	created := same("after a create")
	assert.NotEmpty(t, created)
	_, kept := s.decisionsComponents.get([2]string{p.ID, "main"})
	require.True(t, kept, "the store keeps the component")
	assert.Equal(t, created, same("asked again with nothing written"))

	_, err = s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{
		ledgerRecord("a", venue.ReviewStateRejected, "2026-12-02T10:00:00Z"),
	})
	require.NoError(t, err)
	updated := same("after an update")
	assert.NotEqual(t, created, updated)

	_, err = s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{
		ledgerRecord("b", "", "2026-12-03T10:00:00Z"),
	})
	require.NoError(t, err)
	retracted := same("after a retraction")
	assert.NotEqual(t, updated, retracted)

	require.NoError(t, s.RecordDraftBases(ctx, p.ID, "main", []platstore.DraftBasis{{ItemName: "en.json", Unit: "c", Variant: "nb", Basis: sourceRevision("c")}}))
	same("after a draft stamp")

	// A removal, as a block's removal takes its decisions with it.
	_, err = s.db.ExecContext(ctx, `DELETE FROM unit_decisions WHERE project_id=$1 AND stream='main' AND unit='a'`, p.ID)
	require.NoError(t, err)
	removed := same("after a removal")
	assert.NotEqual(t, retracted, removed)
}

// TestDecisionsComponent_ALateCommitIsNotMissed: a write whose transaction
// began before the store computed and kept the component, and committed
// after, is in the next answer.
func TestDecisionsComponent_ALateCommitIsNotMissed(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", []*model.Block{
		blockWithTarget("slow", "slow", "S", model.TargetStatusTranslated),
		blockWithTarget("quick", "quick", "Q", model.TargetStatusTranslated),
	}))

	slow, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer slow.Rollback() //nolint:errcheck // committed below; a failed test leaves it to roll back
	_, err = upsertUnitDecisionsTx(ctx, slow, p.ID, "main", []venue.UnitDecision{ledgerRecord("slow", venue.ReviewStateApproved, "2026-12-01T10:00:00Z")})
	require.NoError(t, err)
	_, err = s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{ledgerRecord("quick", venue.ReviewStateApproved, "2026-12-01T10:00:00Z")})
	require.NoError(t, err)

	before, err := s.DecisionsComponent(ctx, p.ID, "main")
	require.NoError(t, err)
	require.Equal(t, foldedLedger(t, s, p.ID), before)

	require.NoError(t, slow.Commit())

	after, err := s.DecisionsComponent(ctx, p.ID, "main")
	require.NoError(t, err)
	assert.Equal(t, foldedLedger(t, s, p.ID), after)
	assert.NotEqual(t, before, after, "the late commit changed the ledger")
}
