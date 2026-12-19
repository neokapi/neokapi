package store

import (
	"context"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

var _ platstore.TargetAuthorStore = (*PostgresStore)(nil)

// targetContentChangeTypes are the block_history change types that record a
// translation being written. The same table holds the decision rows the ledger
// files (change_type 'decision', whose author is the decider) and the rows a
// settled projection writes (author 'system'), and neither of those names who
// wrote the wording now under review.
const targetContentChangeTypes = `('target_added', 'target_modified')`

// targetAuthorColumn is who answers for a translation row: the person who
// wrote it by hand, or else the member who directed the tool, agent or push
// that wrote it (directed_by). Empty names nobody: a run or a connector fetch
// wrote it with no acting member.
const targetAuthorColumn = `COALESCE(NULLIF(author, ''), directed_by)`

// targetDirectedColumn is whether the member targetAuthorColumn names
// directed the wording rather than wrote it by hand: an agent, a model or a
// tool wrote it for them. A push sets it only for a write it declares an
// agent's or a tool's, and a row written before the column reads as
// written by hand.
const targetDirectedColumn = `directed`

// latestTargetRows selects, for each (block, locale) pair of $3.., the latest
// content change on the streams $2, with the columns cols. A pair's latest
// change decides it, whoever it names: wording a run wrote over a person's
// is no longer that person's.
func latestTargetRows(cols string, blockIDs, locales []string) string {
	return `SELECT DISTINCT ON (block_id, locale) block_id, locale, ` + cols + `
		FROM block_history
		WHERE project_id = $1 AND stream = ANY($2)
		  AND change_type IN ` + targetContentChangeTypes + `
		  AND block_id IN (` + placeholderList("pg", 3, len(blockIDs)) + `)
		  AND locale IN (` + placeholderList("pg", 3+len(blockIDs), len(locales)) + `)
		ORDER BY block_id, locale, id DESC`
}

func targetArgs(projectID, stream string, blockIDs, locales []string) []any {
	args := []any{projectID, historyStreams(stream)}
	args = append(args, anyStrings(blockIDs)...)
	return append(args, anyStrings(locales)...)
}

// LastTargetAuthors returns who answers for the current wording of each
// (block, locale) target. DISTINCT ON keeps one row per pair, the newest by
// id, and the whole batch travels in one query so a bulk approval costs one
// round trip rather than one per block.
func (s *PostgresStore) LastTargetAuthors(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]string, error) {
	return lastTargetAuthorsOn(ctx, s.db, projectID, stream, blockIDs, locales)
}

// lastTargetAuthorsOn is LastTargetAuthors on q, which is the pool or one
// transaction.
func lastTargetAuthorsOn(ctx context.Context, q Runner, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]string, error) {
	out := map[platstore.TargetRef]string{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, latestTargetRows(targetAuthorColumn, blockIDs, locales),
		targetArgs(projectID, stream, blockIDs, locales)...)
	if err != nil {
		return nil, fmt.Errorf("query last target authors: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TargetRef
		var author string
		if err := rows.Scan(&ref.BlockID, &ref.Locale, &author); err != nil {
			return nil, fmt.Errorf("scan last target author: %w", err)
		}
		if author != "" {
			out[ref] = author
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate last target authors: %w", err)
	}
	return out, nil
}

// DirectedTargets implements platstore.TargetAuthorStore.
func (s *PostgresStore) DirectedTargets(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]bool, error) {
	out := map[platstore.TargetRef]bool{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, latestTargetRows(targetAuthorColumn+`, `+targetDirectedColumn, blockIDs, locales),
		targetArgs(projectID, stream, blockIDs, locales)...)
	if err != nil {
		return nil, fmt.Errorf("query directed targets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TargetRef
		var answers string
		var directed bool
		if err := rows.Scan(&ref.BlockID, &ref.Locale, &answers, &directed); err != nil {
			return nil, fmt.Errorf("scan directed target: %w", err)
		}
		if answers != "" {
			out[ref] = directed
		}
	}
	return out, rows.Err()
}

// RecordSelfReview implements platstore.TargetAuthorStore.
func (s *PostgresStore) RecordSelfReview(ctx context.Context, projectID, stream, blockID, locale, member, text string) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, author)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		projectID, storeutil.DefaultStream(stream), blockID, locale, platstore.HistorySelfReview, text, member); err != nil {
		return fmt.Errorf("record the self-review of %s/%s: %w", blockID, locale, err)
	}
	return nil
}

// SelfReviews implements platstore.TargetAuthorStore.
func (s *PostgresStore) SelfReviews(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]platstore.SelfReview, error) {
	out := map[platstore.TargetRef]platstore.SelfReview{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	args := []any{projectID, storeutil.DefaultStream(stream), platstore.HistorySelfReview}
	args = append(args, anyStrings(blockIDs)...)
	args = append(args, anyStrings(locales)...)
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT ON (block_id, locale) block_id, locale, author, created_at, text
		FROM block_history
		WHERE project_id = $1 AND stream = $2 AND change_type = $3
		  AND block_id IN (`+placeholderList("pg", 4, len(blockIDs))+`)
		  AND locale IN (`+placeholderList("pg", 4+len(blockIDs), len(locales))+`)
		ORDER BY block_id, locale, id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("query self-reviews: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TargetRef
		var sr platstore.SelfReview
		if err := rows.Scan(&ref.BlockID, &ref.Locale, &sr.By, &sr.At, &sr.Text); err != nil {
			return nil, fmt.Errorf("scan self-review: %w", err)
		}
		out[ref] = sr
	}
	return out, rows.Err()
}
