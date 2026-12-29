package sqlitestore

import (
	"context"
	"encoding/json"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/venue"
)

// EachOriginal reads the originals and what is open about them in one query,
// as the PostgreSQL store does.
func (s *SQLiteStore) EachOriginal(ctx context.Context, query platstore.OriginalsQuery, fn func(sb *venue.StoredBlock, at platstore.OriginalState) error) error {
	keys, all := query.LanguageKeys()
	languages, err := json.Marshal(append([]string{}, keys...))
	if err != nil {
		return fmt.Errorf("read originals: %w", err)
	}
	args := []any{query.ProjectID, storeutil.DefaultStream(query.Stream), string(languages), all, storeutil.WhiteSpace}
	inItems := ""
	if query.Items != nil {
		items, err := json.Marshal(query.Items)
		if err != nil {
			return fmt.Errorf("read originals: %w", err)
		}
		inItems = ` AND b.item_name IN (SELECT value FROM json_each(?6))`
		args = append(args, string(items))
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.id, b.project_id, b.item_name, b.source_id, b.name, b.type, b.mime_type, b.translatable,
			b.content_hash, b.context_hash, b.source_revision, b.source_json, b.properties, b.overlays, b.stored_at, b.updated_at,
			COALESCE(w.languages, 0) < ?4 OR o.id IS NOT NULL
				OR COALESCE(w.first_rev <> b.source_revision OR w.last_rev <> b.source_revision, 0),
			b.position, COALESCE(n.annotations, '')
		 FROM blocks b
		 LEFT JOIN (
			SELECT t.block_id, sum(t.locale IN (SELECT value FROM json_each(?3)) AND trim(t.text, ?5) <> '') AS languages,
				min(NULLIF(json_extract(t.target_json, '$.derived.rev'), '')) AS first_rev,
				max(NULLIF(json_extract(t.target_json, '$.derived.rev'), '')) AS last_rev
			FROM translations t
			WHERE ?4 > 0 AND t.project_id = ?1 AND t.stream = ?2
				AND substr(t.locale, 1, instr(t.locale || ';', ';') - 1) IN (SELECT value FROM json_each(?3))
			GROUP BY t.block_id) w ON w.block_id = b.id
		 LEFT JOIN (
			SELECT DISTINCT b.id FROM unit_decisions d
			JOIN blocks b ON b.project_id = d.project_id AND b.stream = d.stream
				AND b.item_name = d.item_name AND b.source_id = d.unit
			WHERE ?4 > 0 AND d.project_id = ?1 AND d.stream = ?2 AND NOT `+draftCurrent+`
				AND (d.review_state = '`+venue.ReviewStateRejected+`' OR `+basisStale+`)) o ON o.id = b.id
		 LEFT JOIN (
			SELECT a.block_id, json_group_object(a.kind, CAST(a.payload AS TEXT)) AS annotations FROM annotations a
			WHERE a.project_id = ?1 AND a.stream = ?2 GROUP BY a.block_id) n ON n.block_id = b.id
		 WHERE b.project_id = ?1 AND b.stream = ?2 AND b.translatable`+inItems, args...)
	if err != nil {
		return fmt.Errorf("read originals: %w", err)
	}
	defer rows.Close()
	return bstore.ScanOriginals(rows, scanStoredBlock, fn)
}
