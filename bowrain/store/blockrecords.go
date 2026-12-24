package store

import (
	"context"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/venue"
)

var _ platstore.BlockRecordsReader = (*PostgresStore)(nil)

// DecisionsOn implements platstore.BlockRecordsReader. The decisions of a
// retired item stay in the ledger and are left out here.
func (s *PostgresStore) DecisionsOn(ctx context.Context, projectID, stream, itemName string, units, variants []string) ([]venue.UnitDecision, error) {
	if len(units) == 0 || len(variants) == 0 {
		return nil, nil
	}
	stream = storeutil.DefaultStream(stream)
	return queryUnitDecisions(ctx, s.db, projectID, stream,
		`SELECT `+unitDecisionColumns+`
		 FROM unit_decisions
		 WHERE project_id=$1 AND stream=$2 AND unit = ANY($4) AND variant = ANY($5)
		   AND item_id = (SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name=$3 AND `+itemIsLive+`)
		 ORDER BY unit, variant`,
		projectID, stream, itemName, units, variants)
}

// LatestContentChanges implements platstore.BlockRecordsReader. It looks each
// block up through the index on (project, stream, block, locale), so it costs
// the changes of the blocks it names in one language. A retired item's blocks
// keep their history under a stream value of its own, which this never reads.
func (s *PostgresStore) LatestContentChanges(ctx context.Context, projectID, stream string, blockIDs []string, variant string) (map[string]platstore.BlockHistoryEntry, error) {
	out := make(map[string]platstore.BlockHistoryEntry, len(blockIDs))
	if len(blockIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.id, h.id, h.change_type, h.origin, h.author, h.actor_role, h.edit_reason, h.correlation_id, h.basis, h.basis_from, h.created_at
		 FROM unnest($1::text[]) AS b(id)
		 CROSS JOIN LATERAL (
		   SELECT id, change_type, origin, author, actor_role, edit_reason, correlation_id, basis, basis_from, created_at
		   FROM block_history
		   WHERE project_id = $2 AND stream = $3 AND block_id = b.id AND locale = $4
		     AND change_type IN `+contentHistoryTypes+`
		   ORDER BY id DESC LIMIT 1) h`,
		blockIDs, projectID, storeutil.DefaultStream(stream), variant)
	if err != nil {
		return nil, fmt.Errorf("query latest content changes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var e platstore.BlockHistoryEntry
		if err := rows.Scan(&id, &e.Seq, &e.ChangeType, &e.Origin, &e.Author, &e.ActorRole, &e.EditReason,
			&e.CorrelationID, &e.Basis, &e.BasisFrom, &e.Timestamp); err != nil {
			return nil, fmt.Errorf("scan latest content change: %w", err)
		}
		out[id] = e
	}
	return out, rows.Err()
}
