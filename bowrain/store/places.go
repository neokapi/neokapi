package store

import (
	"context"
	"database/sql"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

var _ platstore.TextPlaceReader = (*PostgresStore)(nil)

// BlockPlaces implements platstore.TextPlaceReader. It starts from the
// project's streams, so that each text is one lookup by its primary key.
func (s *PostgresStore) BlockPlaces(ctx context.Context, projectID string, blockIDs []string) ([]platstore.TextPlace, error) {
	return s.textPlaces(ctx, `SELECT b.stream, b.item_name, b.id, COALESCE(NULLIF(b.source_id, ''), b.id)
		FROM streams s
		JOIN blocks b ON b.project_id = s.project_id AND b.stream = s.name
		JOIN items i ON i.project_id = b.project_id AND i.stream = b.stream AND i.name = b.item_name AND i.retired_at IS NULL
		WHERE s.project_id = $1 AND b.id = ANY($2)
		ORDER BY b.stream, b.id`, projectID, blockIDs)
}

// ItemPlaces implements platstore.TextPlaceReader.
func (s *PostgresStore) ItemPlaces(ctx context.Context, projectID string, names []string) ([]platstore.TextPlace, error) {
	return s.textPlaces(ctx, `SELECT i.stream, i.name, '', ''
		FROM streams s
		JOIN items i ON i.project_id = s.project_id AND i.stream = s.name
		WHERE s.project_id = $1 AND i.name = ANY($2) AND i.retired_at IS NULL
		ORDER BY i.stream, i.name`, projectID, names)
}

func (s *PostgresStore) textPlaces(ctx context.Context, query, projectID string, keys []string) ([]platstore.TextPlace, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, query, projectID, keys)
	if err != nil {
		return nil, fmt.Errorf("read places of texts: %w", err)
	}
	defer func(rows *sql.Rows) { _ = rows.Close() }(rows)
	var out []platstore.TextPlace
	for rows.Next() {
		var p platstore.TextPlace
		if err := rows.Scan(&p.Stream, &p.ItemName, &p.BlockID, &p.Unit); err != nil {
			return nil, fmt.Errorf("scan place of a text: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
