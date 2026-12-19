package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// countingRunner counts the statements sent through a transaction.
type countingRunner struct {
	*sql.Tx
	statements int
}

func (r *countingRunner) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	r.statements++
	return r.Tx.ExecContext(ctx, q, args...)
}

func (r *countingRunner) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	r.statements++
	return r.Tx.QueryContext(ctx, q, args...)
}

func (r *countingRunner) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	r.statements++
	return r.Tx.QueryRowContext(ctx, q, args...)
}

// A push that sends again every record the store holds reads the item ids and
// the stored rows once and writes nothing, however many records it carries.
func TestUpsertUnitDecisions_AnIdenticalPushReadsOnce(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	const units = 300
	var blocks []*model.Block
	var records []venue.UnitDecision
	for i := range units {
		unit := fmt.Sprintf("u%03d", i)
		item := fmt.Sprintf("file%d.json", i%3)
		if i%3 == 0 {
			blocks = append(blocks, blockWithTarget(unit, unit, "T", model.TargetStatusTranslated))
		}
		r := ledgerRecord(unit, venue.ReviewStateApproved, "2026-12-01T10:00:00Z")
		r.ItemName = item
		records = append(records, r)
	}
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "file0.json", blocks))
	changed, err := s.UpsertUnitDecisions(ctx, p.ID, "main", records)
	require.NoError(t, err)
	require.Equal(t, units, changed)

	tx, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback() //nolint:errcheck // read only
	counted := &countingRunner{Tx: tx}
	changed, err = upsertUnitDecisionsTx(ctx, counted, p.ID, "main", records)
	require.NoError(t, err)
	assert.Zero(t, changed)
	t.Logf("an identical push of %d records sent %d statements", units, counted.statements)
	assert.Equal(t, 2, counted.statements, "one read of the item ids and one of the stored rows")
}

// Two records of one unit in one batch are judged in order, the second
// against the row the first left: the later record stands either way round.
func TestUpsertUnitDecisions_TwoRecordsOfOneUnitInABatch(t *testing.T) {
	older := ledgerRecord("u", venue.ReviewStateApproved, "2026-12-01T10:00:00Z")
	newer := ledgerRecord("u", venue.ReviewStateRejected, "2026-12-02T10:00:00Z")
	for name, batch := range map[string][]venue.UnitDecision{
		"older first": {older, newer},
		"newer first": {newer, older},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := t.Context()
			p := createTestProject(t, s)
			_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", batch)
			require.NoError(t, err)
			held, err := s.ListUnitDecisions(ctx, p.ID, "main")
			require.NoError(t, err)
			require.Len(t, held, 1)
			assert.Equal(t, venue.ReviewStateRejected, held[0].ReviewState)
			assert.Equal(t, newer.Updated, held[0].Updated)
		})
	}
}
