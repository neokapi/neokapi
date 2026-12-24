package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A rejected translation that somebody wrote again before a write set the
// draft mark carries none. Version 115 marks it, so that no run drafts over
// it. A rejected translation whose latest change came before the rejection
// stays owed a draft. No record says whether either person could review, so
// both wait for a reviewer, and the first decision of one ends that.
func TestMigrations_ARewrittenRejectionIsMarked(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", []*model.Block{
		blockWithTarget("rewritten", "Hello", "Hei", model.TargetStatusTranslated),
		blockWithTarget("left", "Goodbye", "Ha det", model.TargetStatusTranslated),
	}))
	for _, unit := range []string{"rewritten", "left"} {
		_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{{
			ItemName: "en.json", Unit: unit, Variant: "nb",
			Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
			Revision: nbRevision(t, s, p.ID, unit), Basis: storedRow(t, s, p.ID, unit).SourceRevision,
			DecidedBy: "u-reviewer", Updated: "2026-08-04T10:00:00Z",
		}})
		require.NoError(t, err)
	}
	require.NoError(t, s.StoreBlocks(ctx, p.ID, "main", []*model.Block{func() *model.Block {
		b := storedRow(t, s, p.ID, "rewritten").Block
		b.SetTargetText("nb", "Hallo")
		return b
	}()}))
	// What the store held before the write set the mark.
	_, err := s.db.ExecContext(ctx, `ALTER TABLE unit_decisions DROP COLUMN by_reviewer`)
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, `UPDATE unit_decisions SET draft_basis = '', updated_at = NOW() - INTERVAL '1 minute' WHERE project_id = $1`, p.ID)
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, `UPDATE block_history SET created_at = NOW() - INTERVAL '1 hour' WHERE project_id = $1 AND text = 'Ha det'`, p.ID)
	require.NoError(t, err)
	drafted := func(unit string) bool {
		t.Helper()
		var basis string
		require.NoError(t, s.db.QueryRowContext(ctx,
			`SELECT draft_basis FROM unit_decisions WHERE project_id = $1 AND unit = $2`, p.ID, unit).Scan(&basis))
		return basis != ""
	}
	waiting := func() int {
		t.Helper()
		_, n, err := s.ListPendingReview(ctx, platstore.PendingReviewQuery{ProjectID: p.ID, Stream: "main"})
		require.NoError(t, err)
		return n
	}
	for range 2 {
		_, err = s.db.ExecContext(ctx, `DELETE FROM store_schema_migrations WHERE version >= 115`)
		require.NoError(t, err)
		require.NoError(t, storage.MigratePostgresNS(s.db, "store_schema_migrations", Migrations))
		assert.True(t, drafted("rewritten"))
		assert.False(t, drafted("left"))
		assert.Equal(t, 2, waiting())
	}

	d := venue.UnitDecision{
		ItemName: "en.json", Unit: "left", Variant: "nb",
		Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
		Revision: nbRevision(t, s, p.ID, "left"), Basis: storedRow(t, s, p.ID, "left").SourceRevision,
		DecidedBy: "u-reviewer", DecidedAt: "2026-08-05T10:00:00Z", Updated: "2026-08-05T10:00:00Z",
	}
	// Another writer repeats the verdict, which says nothing about whoever gave it.
	_, err = s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{d})
	require.NoError(t, err)
	assert.Equal(t, 2, waiting())
	d.DecidedAt, d.Updated = "2026-08-06T10:00:00Z", "2026-08-06T10:00:00Z"
	_, err = s.UpsertUnitDecisions(platstore.WithReviewer(ctx, "u-reviewer"), p.ID, "main", []venue.UnitDecision{d})
	require.NoError(t, err)
	assert.Equal(t, 1, waiting(), "a reviewer has decided on it")
}
