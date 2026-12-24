package sqlitestore

import (
	"context"
	"encoding/json"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// EachSourceText reads the source texts in one query, and decodes nothing but
// the source.
func (s *SQLiteStore) EachSourceText(ctx context.Context, query platstore.SourceTextQuery, fn func(platstore.SourceText) error) error {
	of, args := "", []any{query.ProjectID, storeutil.DefaultStream(query.Stream), true}
	if query.Items != nil {
		items, err := json.Marshal(query.Items)
		if err != nil {
			return fmt.Errorf("read source texts: %w", err)
		}
		of, args = " AND b.item_name IN (SELECT value FROM json_each(?))", append(args, string(items))
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.item_name, b.id, b.source_id, b.name, b.source_json FROM blocks b
		 WHERE b.project_id = ? AND b.stream = ? AND b.translatable = ?`+of+`
		 ORDER BY `+bstore.BlockListOrder, args...)
	if err != nil {
		return fmt.Errorf("read source texts: %w", err)
	}
	defer rows.Close()
	return bstore.ScanSourceTexts(rows, fn)
}
