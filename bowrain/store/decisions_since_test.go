package store

import (
	"strconv"
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// heldLedger is a client's copy of the ledger, reconciled the way a pull
// reconciles it: a record replaces the held one unless the held one is as new
// or newer, and nothing is ever removed.
type heldLedger map[string]venue.UnitDecision

func (h heldLedger) reconcile(records []venue.UnitDecision) {
	for _, d := range records {
		k := d.ItemName + "|" + d.Unit + "|" + d.Variant
		if prev, ok := h[k]; ok && prev.Updated != "" && d.Updated != "" && d.Updated <= prev.Updated {
			continue
		}
		h[k] = d
	}
}

func keysOf(records []venue.UnitDecision) []string {
	out := make([]string, 0, len(records))
	for _, d := range records {
		out = append(out, d.Unit)
	}
	return out
}

func ledgerRecord(unit, review, at string) venue.UnitDecision {
	return venue.UnitDecision{
		ItemName:    "en.json",
		Unit:        unit,
		Variant:     "nb",
		Status:      string(model.TargetStatusTranslated),
		Basis:       sourceRevision(unit),
		ReviewState: review,
		DecidedBy:   "reviewer@example.com",
		DecidedAt:   at,
		Updated:     at,
	}
}

// TestListUnitDecisionsSince_AnIncrementalPullMatchesAFullOne: a client that
// pulls the ledger once in full and then only what was written since its
// position ends up holding exactly what a client that pulls the whole ledger
// every time holds, after creates, updates, retractions and a draft stamp. The
// part read is exactly the records a transaction at or after the position
// wrote. Which records those are depends on the other transactions running in
// the database (the position is the oldest one still running), so each read
// is held to that set, and to holding every record the test changed.
func TestListUnitDecisionsSince_AnIncrementalPullMatchesAFullOne(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)

	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", []*model.Block{
		blockWithTarget("a", "a", "A", model.TargetStatusTranslated),
		blockWithTarget("b", "b", "B", model.TargetStatusTranslated),
		blockWithTarget("c", "c", "C", model.TargetStatusTranslated),
		blockWithTarget("d", "d", "D", model.TargetStatusTranslated),
	}))
	_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{
		ledgerRecord("a", venue.ReviewStateApproved, "2026-12-01T10:00:00Z"),
		ledgerRecord("b", venue.ReviewStateApproved, "2026-12-01T10:00:00Z"),
		ledgerRecord("c", venue.ReviewStateApproved, "2026-12-01T10:00:00Z"),
	})
	require.NoError(t, err)

	first, position, err := s.ListUnitDecisionsSince(ctx, p.ID, "main", 0)
	require.NoError(t, err)
	require.Len(t, first, 3, "position 0 reads the whole ledger")
	require.Positive(t, position)
	whole, err := s.ListUnitDecisions(ctx, p.ID, "main")
	require.NoError(t, err)
	assert.Equal(t, whole, first, "a read from 0 is the whole ledger, in its order")

	incremental, full := heldLedger{}, heldLedger{}
	incremental.reconcile(first)
	full.reconcile(first)

	// Nothing written since by this test: only what other transactions
	// still running at the first read may have kept in range.
	none, again, err := s.ListUnitDecisionsSince(ctx, p.ID, "main", position)
	require.NoError(t, err)
	assert.ElementsMatch(t, writtenSince(t, s, p.ID, position), keysOf(none))
	assert.GreaterOrEqual(t, again, position)

	// A create, an update and a retraction.
	_, err = s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{
		ledgerRecord("d", venue.ReviewStateApproved, "2026-12-02T10:00:00Z"),
		ledgerRecord("a", venue.ReviewStateRejected, "2026-12-02T10:00:00Z"),
		ledgerRecord("b", "", "2026-12-02T10:00:00Z"),
	})
	require.NoError(t, err)

	changed, next, err := s.ListUnitDecisionsSince(ctx, p.ID, "main", position)
	require.NoError(t, err)
	assert.Subset(t, keysOf(changed), []string{"a", "b", "d"}, "every record written since the position")
	assert.ElementsMatch(t, writtenSince(t, s, p.ID, position), keysOf(changed), "and only those")
	assert.GreaterOrEqual(t, next, position)

	incremental.reconcile(changed)
	all, err := s.ListUnitDecisions(ctx, p.ID, "main")
	require.NoError(t, err)
	full.reconcile(all)
	assert.Equal(t, full, incremental)
	assert.Equal(t, venue.ReviewStateRejected, incremental["en.json|a|nb"].ReviewState)
	assert.Empty(t, incremental["en.json|b|nb"].ReviewState, "the retraction arrives")

	// A write outside the upsert, the draft stamp, is a write too: the row
	// arrives again, unchanged in every field a pull carries.
	require.NoError(t, s.RecordDraftBases(ctx, p.ID, "main", []platstore.DraftBasis{{ItemName: "en.json", Unit: "c", Variant: "nb", Basis: sourceRevision("c")}}))
	stamped, last, err := s.ListUnitDecisionsSince(ctx, p.ID, "main", next)
	require.NoError(t, err)
	assert.Contains(t, keysOf(stamped), "c")
	assert.ElementsMatch(t, writtenSince(t, s, p.ID, next), keysOf(stamped))
	assert.GreaterOrEqual(t, last, next)
	incremental.reconcile(stamped)
	all, err = s.ListUnitDecisions(ctx, p.ID, "main")
	require.NoError(t, err)
	full.reconcile(all)
	assert.Equal(t, full, incremental)
}

// writtenSince names the units of the project's main-stream ledger rows a
// transaction at or after since wrote.
func writtenSince(t *testing.T, s *PostgresStore, projectID string, since int64) []string {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(),
		`SELECT unit FROM unit_decisions WHERE project_id=$1 AND stream='main' AND written_xid >= $2::text::xid8`,
		projectID, strconv.FormatInt(since, 10))
	require.NoError(t, err)
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var u string
		require.NoError(t, rows.Scan(&u))
		out = append(out, u)
	}
	require.NoError(t, rows.Err())
	return out
}

// TestListUnitDecisionsSince_ALateCommitIsNotSkipped: a write that commits
// after a read has returned its position is read from that position, however
// long before the read the write's transaction began. This is what keeps a
// transaction id, and not a time or a sequence, the position.
func TestListUnitDecisionsSince_ALateCommitIsNotSkipped(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)

	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", []*model.Block{
		blockWithTarget("slow", "slow", "S", model.TargetStatusTranslated),
		blockWithTarget("quick", "quick", "Q", model.TargetStatusTranslated),
	}))

	// The slow writer begins, takes its transaction id and writes, and does
	// not commit.
	slow, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer slow.Rollback() //nolint:errcheck // committed below; a failed test leaves it to roll back
	_, err = upsertUnitDecisionsTx(ctx, slow, p.ID, "main", []venue.UnitDecision{ledgerRecord("slow", venue.ReviewStateApproved, "2026-12-01T10:00:00Z")})
	require.NoError(t, err)

	// A quick writer begins after it and commits first.
	_, err = s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{ledgerRecord("quick", venue.ReviewStateApproved, "2026-12-01T10:00:00Z")})
	require.NoError(t, err)

	held := heldLedger{}
	read, position, err := s.ListUnitDecisionsSince(ctx, p.ID, "main", 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"quick"}, keysOf(read), "the slow write is not visible yet")
	held.reconcile(read)

	require.NoError(t, slow.Commit())

	read, _, err = s.ListUnitDecisionsSince(ctx, p.ID, "main", position)
	require.NoError(t, err)
	assert.Contains(t, keysOf(read), "slow", "the late commit is read from the position the earlier read returned")
	held.reconcile(read)

	all, err := s.ListUnitDecisions(ctx, p.ID, "main")
	require.NoError(t, err)
	full := heldLedger{}
	full.reconcile(all)
	assert.Equal(t, full, held)
}

// TestListUnitDecisionsSince_APositionNotReachedReadsTheWholeLedger: a
// position this database has not issued comes from another history, as a
// client's does after the database is restored from an earlier copy. It is
// answered with the whole ledger and a position this database did issue.
func TestListUnitDecisionsSince_APositionNotReachedReadsTheWholeLedger(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)

	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "en.json", []*model.Block{
		blockWithTarget("a", "a", "A", model.TargetStatusTranslated),
	}))
	_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{ledgerRecord("a", venue.ReviewStateApproved, "2026-12-01T10:00:00Z")})
	require.NoError(t, err)

	const future = int64(1) << 60
	read, position, err := s.ListUnitDecisionsSince(ctx, p.ID, "main", future)
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, keysOf(read))
	assert.Less(t, position, future)
}
