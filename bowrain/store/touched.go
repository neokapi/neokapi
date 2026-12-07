package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
)

var _ platstore.TouchedBlockReader = (*PostgresStore)(nil)

// touchedSelect describes blocks as a feed entry's touched list names them,
// with the collection their file belongs to. $1 is the project and $2 the
// stream.
const touchedSelect = `SELECT b.id, b.content_hash, b.source_id, b.item_name, COALESCE(c.name, '')
	FROM blocks b
	LEFT JOIN items i ON i.project_id = b.project_id AND i.stream = b.stream AND i.name = b.item_name
	LEFT JOIN collections c ON c.project_id = b.project_id AND c.id = i.collection_id`

// correlatedBlocks is the ids of the blocks one correlation id's writes
// changed: the change log a push writes for its source writes, and the block
// history it writes for its translations. Both are read on their
// (project_id, correlation_id) index. $1 is the project, $3 the correlation.
const correlatedBlocks = `SELECT block_id FROM change_log WHERE project_id = $1 AND correlation_id = $3
	UNION SELECT block_id FROM block_history WHERE project_id = $1 AND correlation_id = $3`

func scanTouched(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]platstore.TouchedBlock, error) {
	out := []platstore.TouchedBlock{}
	for rows.Next() {
		var t platstore.TouchedBlock
		if err := rows.Scan(&t.BlockID, &t.ContentHash, &t.SourceID, &t.ItemName, &t.Collection); err != nil {
			return nil, fmt.Errorf("scan touched block: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// BlocksWrittenUnder implements platstore.TouchedBlockReader.
func (s *PostgresStore) BlocksWrittenUnder(ctx context.Context, projectID, stream, correlationID string, limit, offset int) ([]platstore.TouchedBlock, int, error) {
	stream = storeutil.DefaultStream(stream)
	if correlationID == "" || limit <= 0 {
		return []platstore.TouchedBlock{}, 0, nil
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocks b
		WHERE b.project_id = $1 AND b.stream = $2 AND b.id IN (`+correlatedBlocks+`)`,
		projectID, stream, correlationID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count blocks written under %s: %w", correlationID, err)
	}
	rows, err := s.db.QueryContext(ctx, touchedSelect+`
		WHERE b.project_id = $1 AND b.stream = $2 AND b.id IN (`+correlatedBlocks+`)
		ORDER BY b.item_name, b.position, b.id
		LIMIT $4 OFFSET $5`,
		projectID, stream, correlationID, limit, max(offset, 0))
	if err != nil {
		return nil, 0, fmt.Errorf("blocks written under %s: %w", correlationID, err)
	}
	defer rows.Close()
	out, err := scanTouched(rows)
	return out, total, err
}

// TouchedBlocksByID implements platstore.TouchedBlockReader.
func (s *PostgresStore) TouchedBlocksByID(ctx context.Context, projectID, stream string, ids []string) ([]platstore.TouchedBlock, error) {
	stream = storeutil.DefaultStream(stream)
	if len(ids) == 0 {
		return []platstore.TouchedBlock{}, nil
	}
	args := []any{projectID, stream}
	marks := make([]string, len(ids))
	for i, id := range ids {
		args = append(args, id)
		marks[i] = "$" + strconv.Itoa(len(args))
	}
	rows, err := s.db.QueryContext(ctx, touchedSelect+`
		WHERE b.project_id = $1 AND b.stream = $2 AND b.id IN (`+strings.Join(marks, ",")+`)
		ORDER BY b.item_name, b.position, b.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("touched blocks: %w", err)
	}
	defer rows.Close()
	return scanTouched(rows)
}

// TouchedBlockTexts implements platstore.TouchedBlockReader. The refs bind as
// two parallel arrays, and each block's translations aggregate into one JSON
// object of runs by language, so a page of any size is one query.
func (s *PostgresStore) TouchedBlockTexts(ctx context.Context, projectID, stream string, refs []platstore.TouchedBlockRef) (map[platstore.TouchedBlockRef]platstore.TouchedBlockText, error) {
	stream = storeutil.DefaultStream(stream)
	out := map[platstore.TouchedBlockRef]platstore.TouchedBlockText{}
	if len(refs) == 0 {
		return out, nil
	}
	items := make([]string, len(refs))
	units := make([]string, len(refs))
	for i, r := range refs {
		items[i], units[i] = r.ItemName, r.Unit
	}
	rows, err := s.db.QueryContext(ctx, `SELECT k.item, k.unit, b.source_json,
			COALESCE((SELECT jsonb_object_agg(t.locale, t.target_json->'runs') FROM translations t
				WHERE t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id AND t.text <> ''), '{}'::jsonb)
		FROM unnest($3::text[], $4::text[]) AS k(item, unit)
		JOIN blocks b ON b.project_id = $1 AND b.stream = $2 AND b.item_name = k.item
			AND (b.source_id = k.unit OR (b.source_id = '' AND b.id = k.unit))`,
		projectID, stream, items, units)
	if err != nil {
		return nil, fmt.Errorf("touched block texts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TouchedBlockRef
		var source string
		var targets []byte
		if err := rows.Scan(&ref.ItemName, &ref.Unit, &source, &targets); err != nil {
			return nil, fmt.Errorf("scan touched block text: %w", err)
		}
		text := platstore.TouchedBlockText{Source: UnmarshalSourceRuns(source), Targets: map[string][]model.Run{}}
		if err := json.Unmarshal(targets, &text.Targets); err != nil {
			return nil, fmt.Errorf("decode translations of %s %s: %w", ref.ItemName, ref.Unit, err)
		}
		out[ref] = text
	}
	return out, rows.Err()
}
