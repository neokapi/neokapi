package store

import (
	"context"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
)

// EachSourceText reads the source texts in one query, and decodes nothing but
// the source.
//
// It has no way to ask for the texts that contain a word. The text index
// (block_texts) finds them, and it was measured: 50,000 texts are read in less
// time than the index is asked for twenty words. It also keeps texts otherwise
// than model.RunsText reads them, with a name for each variable and in the
// database's lower case, so a caller would miss some.
func (s *PostgresStore) EachSourceText(ctx context.Context, query platstore.SourceTextQuery, fn func(platstore.SourceText) error) error {
	defer observe.StartSpan(ctx, "db.query", "store.EachSourceText")()

	of, args := "", []any{query.ProjectID, storeutil.DefaultStream(query.Stream)}
	if query.Items != nil {
		of, args = " AND b.item_name = ANY ($3)", append(args, query.Items)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.item_name, b.id, b.source_id, b.name, b.source_json FROM blocks b
		 WHERE b.project_id = $1 AND b.stream = $2 AND b.translatable`+of+`
		 ORDER BY `+BlockListOrder, args...)
	if err != nil {
		return fmt.Errorf("read source texts: %w", err)
	}
	defer rows.Close()
	return ScanSourceTexts(rows, fn)
}

// ScanSourceTexts hands fn each row of an EachSourceText query. The SQLite
// store reads its rows through it too.
func ScanSourceTexts(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}, fn func(platstore.SourceText) error) error {
	for rows.Next() {
		var t platstore.SourceText
		var sourceJSON string
		if err := rows.Scan(&t.ItemName, &t.ID, &t.SourceID, &t.Name, &sourceJSON); err != nil {
			return fmt.Errorf("read source texts: %w", err)
		}
		t.Text = model.RunsText(UnmarshalSourceRuns(sourceJSON))
		if err := fn(t); err != nil {
			return err
		}
	}
	return rows.Err()
}
