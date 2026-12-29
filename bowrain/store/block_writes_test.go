package store

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What a write of a file costs the database does not grow with its blocks:
// neither the first write nor one that changes every text, with a translation,
// an approval of it and a proposed approval of the source for each.
func TestStoreBlocksForItem_SendsTheSameStatementsForAnyNumberOfBlocks(t *testing.T) {
	db := pgtest.NewTestDB(t)
	s, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	statements := func(n int) (first, changed int) {
		ctx := t.Context()
		p := createTestProject(t, s)
		var keys []string
		var records []venue.UnitDecision
		for i := range n {
			key := fmt.Sprintf("u%04d", i)
			keys, records = append(keys, key), append(records, approvedUnit(key))
		}
		texts := func(wording string) []*model.Block {
			var blocks []*model.Block
			for _, key := range keys {
				blocks = append(blocks, blockWithTarget(key, wording+key, "T"+wording+key, model.TargetStatusTranslated))
			}
			return blocks
		}
		write := func(blocks []*model.Block) int {
			return len(pgtest.Queries(t, db, func() {
				require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", blocks))
				require.NoError(t, s.SetBlockOrder(ctx, p.ID, "main", "en.json", keys))
			}))
		}
		first = write(texts(""))
		_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", records)
		require.NoError(t, err)
		proposeApprovals(t, s, p.ID)
		return first, write(texts("new "))
	}
	first, changed := statements(2)
	moreFirst, moreChanged := statements(200)
	assert.Equal(t, first, moreFirst, "the first write")
	assert.Equal(t, changed, moreChanged, "a write that changes every text")
}

// Writing back blocks that were read takes the same statements for any number of
// them, with one that was removed since and one whose source changed.
func TestWriteBackBlocks_SendsTheSameStatementsForAnyNumberOfBlocks(t *testing.T) {
	db := pgtest.NewTestDB(t)
	s, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	statements := func(n int) int {
		ctx := t.Context()
		p := createTestProject(t, s)
		var blocks []*model.Block
		for i := range n {
			blocks = append(blocks, blockWithText(fmt.Sprintf("u%04d", i), fmt.Sprintf("Text %d", i)))
		}
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", blocks))
		read, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main"})
		require.NoError(t, err)
		require.Len(t, read, n)
		gone, moved := read[0], read[n-1]
		require.NoError(t, s.DeleteBlock(ctx, p.ID, "main", gone.Block.ID))
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", []*model.Block{blockWithText(moved.SourceID, "Another text")}))

		for _, b := range read {
			b.Block.SetTargetText("nb", "Tekst")
			b.Block.Properties = map[string]string{"translation-origin": "machine"}
		}
		var res platstore.WriteBackResult
		sent := len(pgtest.Queries(t, db, func() {
			res, err = s.WriteBackBlocks(ctx, p.ID, "main", read)
			require.NoError(t, err)
		}))
		assert.ElementsMatch(t, []string{gone.Block.ID, moved.Block.ID}, res.Skipped)

		after, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main"})
		require.NoError(t, err)
		require.Len(t, after, n-1)
		for _, b := range after {
			if b.Block.ID == moved.Block.ID {
				assert.Equal(t, "Another text", b.Block.SourceText())
				assert.Empty(t, b.Block.TargetText("nb"), "a translation of the earlier source")
				continue
			}
			assert.Equal(t, "Tekst", b.Block.TargetText("nb"))
			assert.Equal(t, "machine", b.Block.Properties["translation-origin"])
		}
		return sent
	}
	assert.Equal(t, statements(3), statements(200))
}

// Two blocks of one write that are the same row: the later one stands, as if
// they had been written one after the other.
func TestStoreBlocksForItem_TheLaterOfTwoEqualBlocksStands(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	one := blockWithTarget("u", "Old", "Gammel", model.TargetStatusTranslated)
	two := blockWithText("u", "New")
	two.SetTargetText("de", "Neu")
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", []*model.Block{one, blockWithText("v", "Next"), two}))

	got, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main"})
	require.NoError(t, err)
	require.Len(t, got, 2)
	for _, b := range got {
		if b.SourceID == "u" {
			assert.Equal(t, "New", b.Block.SourceText())
			assert.Equal(t, "Gammel", b.Block.TargetText("nb"))
			assert.Equal(t, "Neu", b.Block.TargetText("de"))
		}
	}
	assert.Equal(t, "u source_added, u target_added nb, v source_added, u source_added, u target_added de", queryText(t, s,
		`SELECT string_agg(b.source_id || ' ' || c.change_type || COALESCE(' ' || c.locale, ''), ', ' ORDER BY c.seq)
		 FROM change_log c JOIN blocks b ON b.project_id = c.project_id AND b.id = c.block_id WHERE c.project_id = $1`, p.ID))
}

// One write that changes several texts judges each of them by its own decision
// and its own proposed approval, and leaves a text it does not change alone.
func TestStoreBlocksForItem_SettlesEveryChangedTextOfAWrite(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	var blocks []*model.Block
	for _, unit := range []string{"a", "b", "c", "d"} {
		blocks = append(blocks, blockWithTarget(unit, unit, "T"+unit, model.TargetStatusTranslated))
	}
	require.NoError(t, s.StoreBlocksForItem(t.Context(), p.ID, "main", "en.json", blocks))
	_, err := s.UpsertUnitDecisions(t.Context(), p.ID, "main", []venue.UnitDecision{approvedUnit("a"), approvedUnit("b"), approvedUnit("c")})
	require.NoError(t, err)
	proposeApprovals(t, s, p.ID)
	states := func() string {
		return queryText(t, s, `SELECT string_agg(b.source_id || ' ' || (t.target_json->>'status'), ', ' ORDER BY b.source_id)
			FROM blocks b JOIN translations t ON t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id
			WHERE b.project_id = $1`, p.ID)
	}
	require.Equal(t, "a established, b established, c established, d translated", states())

	lapses := &platstore.SourceApprovalLapses{}
	ctx := platstore.WithSourceApprovalLapses(t.Context(), lapses)
	stored, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main"})
	require.NoError(t, err)
	slices.SortFunc(stored, func(a, b *venue.StoredBlock) int { return strings.Compare(a.SourceID, b.SourceID) })
	changed := make([]*model.Block, len(stored))
	for i, b := range stored {
		changed[i] = b.Block
		if b.SourceID != "b" {
			changed[i].SetSourceText("new " + b.SourceID)
		}
	}
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", changed))

	assert.Equal(t, "a translated, b established, c translated, d translated", states())
	assert.Equal(t, "a, c", queryText(t, s, `SELECT string_agg(b.source_id, ', ' ORDER BY h.id) FROM block_history h
		JOIN blocks b ON b.project_id = h.project_id AND b.id = h.block_id
		WHERE h.project_id = $1 AND h.author = 'system' AND h.edit_reason = 'source content changed'`, p.ID))
	assert.Equal(t, "a lapsed, b open, c lapsed, d lapsed", queryText(t, s,
		`SELECT string_agg(unit || ' ' || status, ', ' ORDER BY unit) FROM proposed_source_changes WHERE project_id = $1`, p.ID))
	var reported []string
	for _, l := range lapses.All() {
		assert.Equal(t, sourceRevision(l.Unit), l.Revision, l.Unit)
		assert.Equal(t, sourceRevision("new "+l.Unit), l.Current, l.Unit)
		reported = append(reported, l.Unit)
	}
	assert.Equal(t, []string{"a", "c", "d"}, reported)
}

// A file takes over each of the blocks that no file holds, and none that
// another file holds. Of two rows for one key it takes the first.
func TestStoreBlocksForItem_AdoptsEveryBlockOfNoFile(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	named := func(id, name string) *model.Block {
		b := blockWithText(id, name)
		b.Name = name
		return b
	}
	require.NoError(t, s.StoreBlocks(ctx, p.ID, "main", []*model.Block{named("1", "a"), named("2", "b"), named("3", "b")}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "other.json", []*model.Block{named("4", "c")}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json",
		[]*model.Block{named("1", "a"), named("0", "b"), named("2", "b"), named("3", "b"), named("4", "c")}))
	assert.Equal(t, " of no file 3, en.json a 1, en.json b 2, en.json c new, other.json c new", queryText(t, s,
		`SELECT string_agg(item_name || ' ' || COALESCE(NULLIF(source_id, ''), 'of no file') || ' ' || CASE WHEN length(id) = 1 THEN id ELSE 'new' END, ', '
			ORDER BY item_name, source_id) FROM blocks WHERE project_id = $1`, p.ID))
}

// approvedUnit is an approval of the translation "T<unit>" of a text that is
// equal to its unit.
func approvedUnit(unit string) venue.UnitDecision {
	d := ledgerRecord(unit, venue.ReviewStateApproved, "2026-12-01T10:00:00Z")
	d.Status, d.Revision = string(model.TargetStatusEstablished), nbTextRevision("T"+unit)
	return d
}

// proposeApprovals proposes the approval of the source of every block of a
// project.
func proposeApprovals(t *testing.T, s *PostgresStore, projectID string) {
	t.Helper()
	_, err := s.db.ExecContext(t.Context(), `INSERT INTO proposed_source_changes (id, workspace_id, project_id, stream, item_name, block_id, kind, unit, source_revision)
		SELECT project_id || ' ' || source_id, '', project_id, stream, item_name, id, 'approve', source_id, source_revision
		FROM blocks WHERE project_id = $1`, projectID)
	require.NoError(t, err)
}

func queryText(t *testing.T, s *PostgresStore, query string, args ...any) string {
	t.Helper()
	var text string
	require.NoError(t, s.db.QueryRowContext(t.Context(), query, args...).Scan(&text))
	return text
}
