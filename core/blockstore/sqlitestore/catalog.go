package sqlitestore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/blockstore"
)

var _ blockstore.Catalog = (*cacheStore)(nil)

// The type a block was read with sits inside its JSON payload, so the catalog
// reads it with json_extract. The file is a column; a row extracted before the
// column existed leaves it empty, and its payload answers instead. Every query
// is narrowed by the collection index first, so a count over one point reads
// that point's rows and no others.
const (
	documentExpr = `COALESCE(NULLIF(document, ''), json_extract(payload, '$.properties.file'), '')`
	kindExpr     = `COALESCE(json_extract(payload, '$.type'), '')`
	lineExpr     = `COALESCE(json_extract(payload, '$.properties.line'), 0)`
)

// CountBlocks implements blockstore.Catalog.
func (k *cacheStore) CountBlocks(ctx context.Context, q blockstore.CountQuery) ([]blockstore.BlockCount, error) {
	if k.db == nil {
		return nil, blockstore.ErrClosed
	}
	var cols string
	switch q.By {
	case blockstore.CountByCollection:
		cols = `collection, '', ''`
	case blockstore.CountByDocument:
		cols = `collection, ` + documentExpr + `, ''`
	case blockstore.CountByKind:
		cols = `'', '', ` + kindExpr
	default:
		return nil, fmt.Errorf("blockstore: unknown count grouping %q", q.By)
	}
	where, args := collectionFilter(q.Collections)
	rows, err := k.db.QueryContext(ctx, `SELECT `+cols+`, COUNT(*), COALESCE(SUM(translatable), 0)
		FROM blocks`+where+` GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, args...)
	if err != nil {
		return nil, fmt.Errorf("blockstore: count blocks: %w", err)
	}
	defer rows.Close()
	var out []blockstore.BlockCount
	for rows.Next() {
		var c blockstore.BlockCount
		if err := rows.Scan(&c.Collection, &c.Document, &c.Kind, &c.Blocks, &c.Translatable); err != nil {
			return nil, fmt.Errorf("blockstore: scan block count: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("blockstore: count blocks: %w", err)
	}
	return out, nil
}

// ListBlocks implements blockstore.Catalog. A page within a file reads in the
// order the file does: by line where the reader recorded one, then by the order
// extraction wrote the rows in, which is reading order.
func (k *cacheStore) ListBlocks(ctx context.Context, q blockstore.ListQuery) ([]blockstore.Listed, int, error) {
	if k.db == nil {
		return nil, 0, blockstore.ErrClosed
	}
	if q.Limit <= 0 {
		return nil, 0, errors.New("blockstore: a catalog page needs a positive limit")
	}
	where, args := collectionFilter(q.Collections)
	conds := []string{}
	if where != "" {
		conds = append(conds, strings.TrimPrefix(where, " WHERE "))
	}
	if q.Hashes != nil {
		h, hargs := inList("hash", q.Hashes)
		conds = append(conds, h)
		args = append(args, hargs...)
	}
	if q.Document != "" {
		conds = append(conds, documentExpr+` = ?`)
		args = append(args, q.Document)
	}
	if q.ByKind {
		conds = append(conds, kindExpr+` = ?`)
		args = append(args, q.Kind)
	}
	filter := ""
	if len(conds) > 0 {
		filter = ` WHERE ` + strings.Join(conds, " AND ")
	}

	var total int
	if err := k.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocks`+filter, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("blockstore: count selected blocks: %w", err)
	}
	rows, err := k.db.QueryContext(ctx, `SELECT collection, unit, payload FROM blocks`+filter+
		` ORDER BY `+documentExpr+`, `+lineExpr+`, rowid LIMIT ? OFFSET ?`,
		append(args, q.Limit, max(q.Offset, 0))...)
	if err != nil {
		return nil, 0, fmt.Errorf("blockstore: list blocks: %w", err)
	}
	defer rows.Close()
	var out []blockstore.Listed
	for rows.Next() {
		var collection, unit string
		var payload []byte
		if err := rows.Scan(&collection, &unit, &payload); err != nil {
			return nil, 0, fmt.Errorf("blockstore: scan block: %w", err)
		}
		var b blockstore.Block
		if err := json.Unmarshal(payload, &b); err != nil {
			return nil, 0, fmt.Errorf("blockstore: decode block: %w", err)
		}
		out = append(out, blockstore.Listed{Collection: collection, Block: &b, Unit: unit})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("blockstore: list blocks: %w", err)
	}
	return out, total, nil
}

var _ blockstore.UnitLister = (*cacheStore)(nil)

// BlockUnits implements blockstore.UnitLister: every block's document, unit,
// content key and id, read from the columns and the payload's id alone, in
// store order.
func (k *cacheStore) BlockUnits(ctx context.Context, fn func(blockstore.UnitBlock) error) error {
	if k.db == nil {
		return blockstore.ErrClosed
	}
	// A row extracted before the columns existed leaves them empty; its file
	// and id then come from the payload, as they did before.
	rows, err := k.db.QueryContext(ctx, `SELECT `+documentExpr+`,
		COALESCE(NULLIF(unit, ''), json_extract(payload, '$.id'), ''), hash,
		COALESCE(json_extract(payload, '$.id'), '') FROM blocks ORDER BY rowid`)
	if err != nil {
		return fmt.Errorf("blockstore: list block units: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var u blockstore.UnitBlock
		if err := rows.Scan(&u.Document, &u.Unit, &u.Hash, &u.ID); err != nil {
			return fmt.Errorf("blockstore: scan block unit: %w", err)
		}
		if err := fn(u); err != nil {
			return err
		}
	}
	return rows.Err()
}

// collectionFilter is the WHERE clause restricting a query to the named
// collections, which the collection index answers.
func collectionFilter(collections []string) (string, []any) {
	if collections == nil {
		return "", nil
	}
	clause, args := inList("collection", collections)
	return " WHERE " + clause, args
}

// inList is `column IN (...)` over values, false for none.
func inList(column string, values []string) (string, []any) {
	if len(values) == 0 {
		return "0", nil
	}
	marks := make([]string, len(values))
	args := make([]any, len(values))
	for i, v := range values {
		marks[i], args[i] = "?", v
	}
	return column + " IN (" + strings.Join(marks, ",") + ")", args
}

var _ blockstore.SourceFinder = (*cacheStore)(nil)

// BlocksWithSource implements blockstore.SourceFinder.
func (k *cacheStore) BlocksWithSource(ctx context.Context, hashes []string, fn func(blockstore.Listed) error) error {
	if k.db == nil {
		return blockstore.ErrClosed
	}
	if len(hashes) == 0 {
		return nil
	}
	wanted, err := json.Marshal(hashes)
	if err != nil {
		return fmt.Errorf("blockstore: find blocks by source: %w", err)
	}
	rows, err := k.db.QueryContext(ctx, `SELECT collection, unit, payload FROM blocks
		WHERE source_hash IN (SELECT value FROM json_each(?))
		ORDER BY document, `+lineExpr+`, rowid`, string(wanted))
	if err != nil {
		return fmt.Errorf("blockstore: find blocks by source: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var l blockstore.Listed
		var payload []byte
		if err := rows.Scan(&l.Collection, &l.Unit, &payload); err != nil {
			return fmt.Errorf("blockstore: scan block: %w", err)
		}
		l.Block = new(blockstore.Block)
		if err := json.Unmarshal(payload, l.Block); err != nil {
			return fmt.Errorf("blockstore: decode block: %w", err)
		}
		if err := fn(l); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("blockstore: find blocks by source: %w", err)
	}
	return nil
}
