package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// UpdateBlock reads one block, holds its row until the transaction ends, and
// stores what update leaves on it. See store.BlockStore.
//
// The row is read FOR UPDATE, so another write to the block waits for this one,
// and the targets are read on the same transaction. What update judges is the
// block as it is written.
func (s *PostgresStore) UpdateBlock(ctx context.Context, projectID, stream, blockID string, update func(*venue.StoredBlock) error) (*venue.StoredBlock, error) {
	stream = storeutil.DefaultStream(stream)
	ctx, lapses := s.collectLapses(ctx)
	tx, err := beginStreamWrite(ctx, s.db, projectID, stream, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	sb, err := holdBlock(ctx, tx, projectID, stream, blockID)
	if err != nil {
		return nil, err
	}
	if err := update(sb); err != nil {
		return sb, err
	}
	if err := storeBlocksTx(ctx, tx, projectID, stream, "", []*model.Block{sb.Block}, nil); err != nil {
		return sb, err
	}
	// The audit events staged for this write, update's own among them,
	// commit with it.
	if err := auditoutbox.Commit(ctx, tx); err != nil {
		return sb, fmt.Errorf("commit block update: %w", err)
	}
	s.reportLapses(ctx, lapses)
	return sb, nil
}

// holdBlock reads one block with its targets and holds its row until tx ends.
func holdBlock(ctx context.Context, tx *sql.Tx, projectID, stream, blockID string) (*venue.StoredBlock, error) {
	row := tx.QueryRowContext(ctx,
		`SELECT id, project_id, item_name, source_id, name, type, mime_type, translatable, content_hash, context_hash,
			source_revision, source_json, properties, overlays, stored_at, updated_at
		 FROM blocks WHERE project_id=$1 AND stream=$2 AND id=$3
		 FOR UPDATE`, projectID, stream, blockID)
	sb, err := scanStoredBlockPg(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("block %s not found in project %s stream %s: %w", blockID, projectID, stream, err)
	}
	if err != nil {
		return nil, fmt.Errorf("read block %s of project %s stream %s: %w", blockID, projectID, stream, err)
	}
	if err := HydrateOverlays(ctx, tx, "pg", projectID, stream, []*venue.StoredBlock{sb}); err != nil {
		return nil, err
	}
	return sb, nil
}

var _ platstore.BlockReviewStore = (*PostgresStore)(nil)

// ReviewBlock stores the status a review moves and the decision it files on
// one transaction. See platstore.BlockReviewStore.
func (s *PostgresStore) ReviewBlock(ctx context.Context, projectID, stream, blockID, variant string,
	judge func(*venue.StoredBlock, *venue.UnitDecision) (platstore.BlockReview, error),
) (*venue.StoredBlock, error) {
	stream = storeutil.DefaultStream(stream)
	ctx, lapses := s.collectLapses(ctx)
	tx, err := beginStreamWrite(ctx, s.db, projectID, stream, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	sb, err := holdBlock(ctx, tx, projectID, stream, blockID)
	if err != nil {
		return nil, err
	}
	var prev *venue.UnitDecision
	if sb.SourceID != "" {
		if prev, err = unitDecision(ctx, tx, projectID, stream, sb.ItemName, sb.SourceID, variant); err != nil {
			return sb, err
		}
	}
	if prev, err = decidedByReviewer(ctx, tx, projectID, stream, prev); err != nil {
		return sb, err
	}
	review, err := judge(sb, prev)
	if err != nil {
		return sb, err
	}
	if !review.KeepBlock {
		wb, blocks := storeutil.NewWriteBack([]*venue.StoredBlock{sb})
		if err := storeBlocksTx(ctx, tx, projectID, stream, "", blocks, wb); err != nil {
			return sb, err
		}
		if skipped := wb.Skipped(); len(skipped) > 0 {
			return sb, fmt.Errorf("block %s is no longer the row the review holds", skipped[0])
		}
	}
	if _, err := upsertUnitDecisionsTx(ctx, tx, projectID, stream, review.Decisions); err != nil {
		return sb, err
	}
	if err := recordDraftBasesTx(ctx, tx, projectID, stream, review.ClearDrafts); err != nil {
		return sb, err
	}
	if err := approveProposalPg(ctx, tx, true); err != nil {
		return sb, err
	}
	if err := auditoutbox.Commit(ctx, tx); err != nil {
		return sb, fmt.Errorf("commit review of block %s: %w", blockID, err)
	}
	s.reportLapses(ctx, lapses)
	return sb, nil
}
