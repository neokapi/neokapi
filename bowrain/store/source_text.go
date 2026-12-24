package store

import (
	"context"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
)

// sourceTextColumns are what a source text is read from: the document, the
// block's own id, the id and the name its format gives it, and its text.
const sourceTextColumns = `b.item_name, b.id, b.source_id, b.name, b.source_json`

// sourceTextHash is a number for one source text and its place: of the columns
// it is read from, and those the texts are ordered by (BlockListOrder, with the
// position in the document). A mark is these numbers combined over the rows
// sourceTextsOf selects, so a row that comes, goes or stops being text changes
// it too. The hash of a record takes each column by itself: a value that moves
// from one column to the next gives another number.
const sourceTextHash = `hash_record_extended(ROW(` + sourceTextColumns + `, ` + BlockListOrder + `), 0)`

// sourceTextsOf is the condition that selects the texts of query, by the
// project, the stream, whether the block is text at all, and the document. The
// read and the mark both go by it.
func sourceTextsOf(query platstore.SourceTextQuery) (where string, args []any) {
	where, args = "b.project_id = $1 AND b.stream = $2 AND b.translatable", []any{query.ProjectID, storeutil.DefaultStream(query.Stream)}
	if query.Items != nil {
		where, args = where+" AND b.item_name = ANY ($3)", append(args, query.Items)
	}
	return where, args
}

// EachSourceText reads the source texts in one query, and decodes nothing but
// the source.
//
// It has no way to ask for the texts that contain a word. The text index
// (block_texts) finds them, and it was measured: 50,000 texts are read in less
// time than the index is asked for twenty words. It also keeps texts otherwise
// than model.RunsText reads them, with a name for each variable and in the
// database's lower case, so a caller would miss some.
func (s *PostgresStore) EachSourceText(ctx context.Context, query platstore.SourceTextQuery, fn func(platstore.SourceText) error) (platstore.SourceMark, error) {
	defer observe.StartSpan(ctx, "db.query", "store.EachSourceText")()

	where, args := sourceTextsOf(query)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+sourceTextColumns+`, `+sourceTextHash+` FROM blocks b
		 WHERE `+where+` ORDER BY `+BlockListOrder, args...)
	if err != nil {
		return "", fmt.Errorf("read source texts: %w", err)
	}
	defer rows.Close()
	var texts, all, one int64
	if err := ScanSourceTexts(rows, func(t platstore.SourceText) error {
		texts, all = texts+1, all^one
		return fn(t)
	}, &one); err != nil {
		return "", err
	}
	return sourceMark(texts, all), nil
}

// SourceTextMark has the database combine the numbers EachSourceText combines,
// so no text leaves it.
func (s *PostgresStore) SourceTextMark(ctx context.Context, query platstore.SourceTextQuery) (platstore.SourceMark, error) {
	defer observe.StartSpan(ctx, "db.query", "store.SourceTextMark")()

	where, args := sourceTextsOf(query)
	var texts, all int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT count(*), coalesce(bit_xor(`+sourceTextHash+`), 0) FROM blocks b WHERE `+where, args...).Scan(&texts, &all); err != nil {
		return "", fmt.Errorf("mark source texts: %w", err)
	}
	return sourceMark(texts, all), nil
}

func sourceMark(texts, all int64) platstore.SourceMark {
	return platstore.SourceMark(fmt.Sprintf("%d:%d", texts, all))
}

// ScanSourceTexts hands fn each row of an EachSourceText query, once the row's
// further columns are in more. The SQLite store reads its rows through it too.
func ScanSourceTexts(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}, fn func(platstore.SourceText) error, more ...any) error {
	for rows.Next() {
		var t platstore.SourceText
		var sourceJSON string
		if err := rows.Scan(append([]any{&t.ItemName, &t.ID, &t.SourceID, &t.Name, &sourceJSON}, more...)...); err != nil {
			return fmt.Errorf("read source texts: %w", err)
		}
		t.Text = model.RunsText(UnmarshalSourceRuns(sourceJSON))
		if err := fn(t); err != nil {
			return err
		}
	}
	return rows.Err()
}
