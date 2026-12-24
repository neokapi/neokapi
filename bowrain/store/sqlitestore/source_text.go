package sqlitestore

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strconv"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// EachSourceText reads the source texts in one query, and decodes nothing but
// the source. Its mark is a hash of the texts it hands over.
func (s *SQLiteStore) EachSourceText(ctx context.Context, query platstore.SourceTextQuery, fn func(platstore.SourceText) error) (platstore.SourceMark, error) {
	of, args := "", []any{query.ProjectID, storeutil.DefaultStream(query.Stream), true}
	if query.Items != nil {
		items, err := json.Marshal(query.Items)
		if err != nil {
			return "", fmt.Errorf("read source texts: %w", err)
		}
		of, args = " AND b.item_name IN (SELECT value FROM json_each(?))", append(args, string(items))
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.item_name, b.id, b.source_id, b.name, b.source_json FROM blocks b
		 WHERE b.project_id = ? AND b.stream = ? AND b.translatable = ?`+of+`
		 ORDER BY `+bstore.BlockListOrder, args...)
	if err != nil {
		return "", fmt.Errorf("read source texts: %w", err)
	}
	defer rows.Close()
	all := fnv.New64a()
	if err := bstore.ScanSourceTexts(rows, func(t platstore.SourceText) error {
		fmt.Fprintf(all, "%q", t)
		return fn(t)
	}); err != nil {
		return "", err
	}
	return platstore.SourceMark(strconv.FormatUint(all.Sum64(), 16)), nil
}

// SourceTextMark reads the texts to mark them: SQLite has no hash of its own.
func (s *SQLiteStore) SourceTextMark(ctx context.Context, query platstore.SourceTextQuery) (platstore.SourceMark, error) {
	return s.EachSourceText(ctx, query, func(platstore.SourceText) error { return nil })
}
