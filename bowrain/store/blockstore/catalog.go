package blockstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/blockstore"
)

var _ blockstore.Catalog = (*pgStore)(nil)

// The catalog reads the block table's own columns (item, type, position,
// translatable) joined to items and collections, the two hops the block
// iterator makes, so a count is one aggregate and a page is one indexed read
// plus the hydration of the page.

// catalogFrom is the join every catalog query reads, with its project and
// stream bound first.
const catalogFrom = ` FROM blocks b
		LEFT JOIN items i ON i.project_id = b.project_id AND i.stream = $2 AND i.name = b.item_name
		LEFT JOIN collections c ON c.project_id = b.project_id AND c.id = i.collection_id
		WHERE b.project_id = $1 AND b.stream = $2`

// CountBlocks implements blockstore.Catalog.
func (s *pgStore) CountBlocks(ctx context.Context, q blockstore.CountQuery) ([]blockstore.BlockCount, error) {
	var cols string
	switch q.By {
	case blockstore.CountByCollection:
		cols = `COALESCE(c.name, ''), '', ''`
	case blockstore.CountByDocument:
		cols = `COALESCE(c.name, ''), b.item_name, ''`
	case blockstore.CountByKind:
		cols = `'', '', b.type`
	default:
		return nil, fmt.Errorf("bowrain/blockstore: unknown count grouping %q", q.By)
	}
	args := []any{s.opts.ProjectID, s.opts.Stream}
	where := ""
	if q.Collections != nil {
		where, args = inClause(" AND COALESCE(c.name, '') IN ", q.Collections, args)
	}
	// The count joins every block of the project to its item, a whole-set
	// read (storage.WholeSetRead): a stale plan after a large push compared
	// every block with every item (#4095). A DB that opens no transaction
	// counts directly.
	var out []blockstore.BlockCount
	count := func(db DB) error {
		rows, err := db.QueryContext(ctx, `SELECT `+cols+`, COUNT(*),
			COALESCE(SUM(CASE WHEN b.translatable THEN 1 ELSE 0 END), 0)`+catalogFrom+where+`
			GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, args...)
		if err != nil {
			return fmt.Errorf("bowrain/blockstore: count blocks: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var c blockstore.BlockCount
			if err := rows.Scan(&c.Collection, &c.Document, &c.Kind, &c.Blocks, &c.Translatable); err != nil {
				return fmt.Errorf("bowrain/blockstore: scan block count: %w", err)
			}
			out = append(out, c)
		}
		return rows.Err()
	}
	begin, ok := s.opts.DB.(storage.TxBeginner)
	if !ok {
		return out, count(s.opts.DB)
	}
	err := storage.WholeSetRead(ctx, begin, func(tx *sql.Tx) error { return count(tx) })
	return out, err
}

// ListBlocks implements blockstore.Catalog. A page reads in document order:
// by file, then by the position each block holds in it.
func (s *pgStore) ListBlocks(ctx context.Context, q blockstore.ListQuery) ([]blockstore.Listed, int, error) {
	if q.Limit <= 0 {
		return nil, 0, errors.New("bowrain/blockstore: a catalog page needs a positive limit")
	}
	args := []any{s.opts.ProjectID, s.opts.Stream}
	var where strings.Builder
	var clause string
	if q.Collections != nil {
		clause, args = inClause(" AND COALESCE(c.name, '') IN ", q.Collections, args)
		where.WriteString(clause)
	}
	if q.Hashes != nil {
		clause, args = inClause(" AND b.content_hash IN ", q.Hashes, args)
		where.WriteString(clause)
	}
	if q.Document != "" {
		args = append(args, q.Document)
		where.WriteString(" AND b.item_name = $" + strconv.Itoa(len(args)))
	}
	if q.ByKind {
		args = append(args, q.Kind)
		where.WriteString(" AND b.type = $" + strconv.Itoa(len(args)))
	}

	var total int
	if err := s.opts.DB.QueryRowContext(ctx, `SELECT COUNT(*)`+catalogFrom+where.String(), args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("bowrain/blockstore: count selected blocks: %w", err)
	}
	pageArgs := append(append([]any(nil), args...), q.Limit, max(q.Offset, 0))
	rows, err := s.opts.DB.QueryContext(ctx, `SELECT b.id, COALESCE(c.name, '')`+catalogFrom+where.String()+`
		ORDER BY b.item_name, b.position, b.id
		LIMIT $`+strconv.Itoa(len(pageArgs)-1)+` OFFSET $`+strconv.Itoa(len(pageArgs)), pageArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("bowrain/blockstore: list blocks: %w", err)
	}
	var ids []string
	collections := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, 0, fmt.Errorf("bowrain/blockstore: scan block: %w", err)
		}
		ids = append(ids, id)
		collections[id] = name
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("bowrain/blockstore: list blocks: %w", err)
	}
	if len(ids) == 0 {
		return []blockstore.Listed{}, total, nil
	}

	stored, err := s.opts.ContentStore.GetBlocks(ctx, platstore.BlockQuery{
		ProjectID: s.opts.ProjectID, Stream: s.opts.Stream, IDs: ids,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("bowrain/blockstore: read listed blocks: %w", err)
	}
	byID := make(map[string]blockstore.Listed, len(stored))
	for _, sb := range stored {
		if kb := toKBF(sb); kb != nil {
			byID[sb.ID] = blockstore.Listed{Collection: collections[sb.ID], Block: kb}
		}
	}
	out := make([]blockstore.Listed, 0, len(ids))
	for _, id := range ids {
		if l, ok := byID[id]; ok {
			out = append(out, l)
		}
	}
	return out, total, nil
}

// inClause appends values to args and returns `prefix($n, ...)`, or a false
// condition for none.
func inClause(prefix string, values []string, args []any) (string, []any) {
	if len(values) == 0 {
		return " AND FALSE", args
	}
	marks := make([]string, len(values))
	for i, v := range values {
		args = append(args, v)
		marks[i] = "$" + strconv.Itoa(len(args))
	}
	return prefix + "(" + strings.Join(marks, ",") + ")", args
}
