package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
)

// The SQLite twins of the Postgres store's rules for a rejected translation
// (bowrain/store/rejected.go).

// rejectionHeld is the SQL twin of platstore.RejectionTally.Holds.
var rejectionHeld = `(d.rejection_basis <> '' AND d.rejection_basis = b.source_revision
	AND d.rejection_count >= ` + strconv.Itoa(tool.MaxRejections) + `)`

// owesDraft says the decision row d rejected a translation of block b that
// nothing has replaced.
var owesDraft = `(d.review_state = 'rejected' AND NOT ` + draftCurrent + ` AND NOT ` + rejectionHeld + `)`

// rejectedRefs lists the block and the language of each rejected translation
// that waits for a new draft, binding the project and the stream.
var rejectedRefs = `SELECT b.id, d.variant FROM unit_decisions d
	JOIN blocks b ON b.project_id = d.project_id AND b.stream = d.stream
		AND b.item_id = d.item_id AND b.source_id = d.unit
	WHERE d.project_id = ? AND d.stream = ? AND ` + owesDraft

// RejectedAwaitingDraft implements platstore.RejectionLedger.
func (s *SQLiteStore) RejectedAwaitingDraft(ctx context.Context, projectID, stream string, blockIDs []string) (map[platstore.TargetRef]bool, error) {
	rows, err := s.db.QueryContext(ctx, rejectedRefs, projectID, storeutil.DefaultStream(stream))
	if err != nil {
		return nil, fmt.Errorf("read the rejected translations: %w", err)
	}
	defer rows.Close()
	wanted := make(map[string]bool, len(blockIDs))
	for _, id := range blockIDs {
		wanted[id] = true
	}
	out := map[platstore.TargetRef]bool{}
	for rows.Next() {
		var ref platstore.TargetRef
		if err := rows.Scan(&ref.BlockID, &ref.Locale); err != nil {
			return nil, fmt.Errorf("scan a rejected translation: %w", err)
		}
		if blockIDs == nil || wanted[ref.BlockID] {
			out[ref] = true
		}
	}
	return out, rows.Err()
}

// rejectedTargets reads each decision that rejects a translation beside the
// translation as it is now, for bstore.TallyRejected, binding the project and
// the stream.
var rejectedTargets = `SELECT d.item_name, d.variant, d.revision, ` + draftCurrent + `,
		NOT ` + basisStale + ` AND (` + draftCurrent + ` OR ` + rejectionHeld + `),
		(SELECT t.target_json FROM translations t
			WHERE t.project_id = b.project_id AND t.stream = b.stream
			AND t.block_id = b.id AND t.locale = d.variant)
	FROM unit_decisions d
	JOIN blocks b ON b.project_id = d.project_id AND b.stream = d.stream
		AND b.item_id = d.item_id AND b.source_id = d.unit
	WHERE d.project_id = ? AND d.stream = ? AND d.review_state = 'rejected' AND b.translatable`

// markWritten stamps the draft mark of each translation of the block that a
// write changed with the source the block holds now, and names the wording of a
// rejection that names none, as the Postgres store does. old holds the
// translations stored before the write.
func markWritten(ctx context.Context, tx *sql.Tx, projectID, stream, blockID string, old map[model.EditionKey]model.Edition, b *model.Block) error {
	src, now := b.EditionKeyOf(model.EditionKey{}), time.Now().UTC().Format(time.RFC3339)
	for key, e := range b.EachEdition {
		held, had := old[key]
		was := model.RunsRevision(key.Canonical(), held.Runs)
		if key == src || model.RunsRevision(key.Canonical(), e.Runs) == was {
			continue
		}
		if !had {
			was = model.AbsentRevision
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE unit_decisions AS d SET draft_basis = b.source_revision, updated_at = ?,
				revision = CASE WHEN d.review_state <> 'rejected' OR d.revision <> '' THEN d.revision
					WHEN d.draft_basis = b.source_revision THEN ? ELSE ? END
			 FROM blocks b
			 WHERE b.project_id = ? AND b.stream = ? AND b.id = ?
				AND d.project_id = ? AND d.stream = ? AND d.item_id = b.item_id AND d.unit = b.source_id
				AND (d.draft_basis <> b.source_revision OR d.review_state = 'rejected' AND d.revision = '')
				AND d.variant = ?`,
			now, model.AbsentRevision, was, projectID, stream, blockID, projectID, stream, bstore.VariantKeyText(key)); err != nil {
			return fmt.Errorf("mark the translations of block %s written: %w", blockID, err)
		}
	}
	return nil
}
