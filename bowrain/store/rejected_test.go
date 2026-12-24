package store_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
)

// rejectionStore is what a rejected translation is followed through, so that
// one test holds both stores to the same rule.
type rejectionStore interface {
	pendingReviewStore
	platstore.DecisionStore
	platstore.RejectionLedger
	StoreBlocks(ctx context.Context, projectID, stream string, blocks []*model.Block) error
}

func TestRejectedTranslation_SQLite(t *testing.T) {
	s, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	runRejectedTranslation(t, s)
}

func TestRejectedTranslation_Postgres(t *testing.T) {
	s, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	runRejectedTranslation(t, s)
}

// runRejectedTranslation follows two translations of one document. A rejected
// one waits for a new draft and for no reviewer, until somebody writes it
// again, whoever that is.
func runRejectedTranslation(t *testing.T, s rejectionStore) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, s.CreateProject(ctx, &platstore.Project{
		ID: "p1", Name: "P", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
	}))
	require.NoError(t, s.StoreItem(ctx, "p1", "main", &platstore.Item{Name: "a.md", Format: "markdown", ItemType: "file"}))
	draft := func(id, source, target string) *model.Block {
		b := model.NewBlock(id, source)
		b.SetTargetText("nb", target)
		b.StampTargetProvenance("nb", model.TargetStatusTranslated, model.Origin{Kind: model.OriginAI})
		return b
	}
	require.NoError(t, s.StoreBlocksForItem(ctx, "p1", "main", "a.md", []*model.Block{
		draft("greeting", "Hello", "Hallo"), draft("farewell", "Goodbye", "Ha det"),
	}))

	row := func(unit string) *venue.StoredBlock {
		t.Helper()
		blocks, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p1", Stream: "main", ItemName: "a.md"})
		require.NoError(t, err)
		for _, b := range blocks {
			if b.SourceID == unit {
				return b
			}
		}
		t.Fatalf("a.md holds no %s", unit)
		return nil
	}
	nb := model.Variant("nb")
	revision := func(unit string) string { return model.EditionRevision(row(unit).Block, nb) }
	// waiting names the units a reviewer is asked about.
	waiting := func() []string {
		t.Helper()
		refs, total, err := s.ListPendingReview(ctx, platstore.PendingReviewQuery{ProjectID: "p1", Stream: "main", Limit: 10})
		require.NoError(t, err)
		units := map[string]string{row("greeting").ID: "greeting", row("farewell").ID: "farewell"}
		out := []string{}
		for _, r := range refs {
			out = append(out, units[r.BlockID])
		}
		assert.Len(t, out, total)
		return out
	}
	// owed reports whether the greeting waits for a new draft, by each read
	// that says so.
	owed := func() bool {
		t.Helper()
		ref := platstore.TargetRef{BlockID: row("greeting").ID, Locale: "nb"}
		all, err := s.RejectedAwaitingDraft(ctx, "p1", "main", nil)
		require.NoError(t, err)
		named, err := s.RejectedAwaitingDraft(ctx, "p1", "main", []string{ref.BlockID})
		require.NoError(t, err)
		assert.Equal(t, all, named)
		other, err := s.RejectedAwaitingDraft(ctx, "p1", "main", []string{row("farewell").ID})
		require.NoError(t, err)
		assert.Empty(t, other, "only the blocks asked about")
		none, err := s.RejectedAwaitingDraft(ctx, "p1", "main", []string{})
		require.NoError(t, err)
		assert.Empty(t, none, "no block is not every block")
		return all[ref]
	}
	reject := func(updated string) {
		t.Helper()
		_, err := s.UpsertUnitDecisions(ctx, "p1", "main", []venue.UnitDecision{{
			ItemName: "a.md", Unit: "greeting", Variant: "nb",
			Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected, DecidedBy: "u-ada",
			Revision: revision("greeting"), Basis: row("greeting").SourceRevision, Updated: updated,
		}})
		require.NoError(t, err)
		// A rejection of a new draft clears the draft mark.
		require.NoError(t, s.RecordDraftBases(ctx, "p1", "main", []platstore.DraftBasis{{ItemName: "a.md", Unit: "greeting", Variant: "nb"}}))
	}
	// write stores the greeting with other Norwegian runs, as an edit does.
	write := func(runs ...model.Run) {
		t.Helper()
		b := row("greeting").Block
		e, _ := b.Edition(nb)
		e.Runs, e.Status = runs, model.Status(model.TargetStatusTranslated)
		b.SetTargetEdition(nb, e)
		require.NoError(t, s.StoreBlocks(ctx, "p1", "main", []*model.Block{b}))
	}
	text := func(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }

	require.ElementsMatch(t, []string{"greeting", "farewell"}, waiting())
	require.False(t, owed())

	reject("2026-09-01T10:00:00Z")
	assert.Equal(t, []string{"farewell"}, waiting(), "a reviewer has decided on the rejected one")
	assert.True(t, owed())

	// A write that leaves the wording is no new draft.
	b := row("greeting").Block
	e, _ := b.Edition(nb)
	e.Status = model.Status(model.TargetStatusDraft)
	b.SetTargetEdition(nb, e)
	require.NoError(t, s.StoreBlocks(ctx, "p1", "main", []*model.Block{b}))
	assert.True(t, owed(), "the wording is still the one rejected")

	write(text("Hei"))
	assert.ElementsMatch(t, []string{"greeting", "farewell"}, waiting(), "the new wording waits for review")
	assert.False(t, owed(), "no run drafts over what somebody wrote")

	// Only a code is new, and the text around it reads the same.
	reject("2026-09-01T11:00:00Z")
	require.True(t, owed())
	write(text("Hei"), model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "x", Data: "{name}"}})
	assert.False(t, owed(), "a code that was missing is a new wording too")
	assert.ElementsMatch(t, []string{"greeting", "farewell"}, waiting())

	// At the stop no run drafts it, so it stays with the reviewers.
	for i := 2; i < tool.MaxRejections; i++ {
		write(text("Utkast"))
		reject("2026-09-01T12:00:00Z")
	}
	write(text("Siste utkast"))
	reject("2026-09-01T13:00:00Z")
	tallies, err := s.ListRejectionTallies(ctx, "p1", "main")
	require.NoError(t, err)
	require.Len(t, tallies, 1)
	require.GreaterOrEqual(t, tallies[0].Count, tool.MaxRejections)
	assert.False(t, owed(), "nobody drafts it any more")
	assert.ElementsMatch(t, []string{"greeting", "farewell"}, waiting(), "a person writes it")
}
