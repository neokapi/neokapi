package sqlitestore

import (
	"context"
	"fmt"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

var _ platstore.TargetAuthorStore = (*SQLiteStore)(nil)

// LastTargetAuthors returns who answers for the current wording of each
// (block, locale) target (latestTargetRows), found in one query rather than
// one per block. A pair nobody answers for is left out.
func (s *SQLiteStore) LastTargetAuthors(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]string, error) {
	out := map[platstore.TargetRef]string{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	query, args := latestTargetRows(projectID, stream, blockIDs, locales)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query last target authors: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TargetRef
		var author string
		var directed bool
		if err := rows.Scan(&ref.BlockID, &ref.Locale, &author, &directed); err != nil {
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

// DirectedTargets implements platstore.TargetAuthorStore, as the Postgres
// store does.
func (s *SQLiteStore) DirectedTargets(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]bool, error) {
	out := map[platstore.TargetRef]bool{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	query, args := latestTargetRows(projectID, stream, blockIDs, locales)
	rows, err := s.db.QueryContext(ctx, query, args...)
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
func (s *SQLiteStore) RecordSelfReview(ctx context.Context, projectID, stream, blockID, locale, member, text string) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, author, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		projectID, storeutil.DefaultStream(stream), blockID, locale, platstore.HistorySelfReview, text, member,
		time.Now().UTC().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("record the self-review of %s/%s: %w", blockID, locale, err)
	}
	return nil
}

// SelfReviews implements platstore.TargetAuthorStore.
func (s *SQLiteStore) SelfReviews(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]platstore.SelfReview, error) {
	out := map[platstore.TargetRef]platstore.SelfReview{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	args := []any{projectID, storeutil.DefaultStream(stream), platstore.HistorySelfReview}
	for _, b := range blockIDs {
		args = append(args, b)
	}
	for _, l := range locales {
		args = append(args, l)
	}
	query := `SELECT block_id, locale, author, created_at, text FROM block_history WHERE id IN (
			SELECT MAX(id) FROM block_history
			WHERE project_id = ? AND stream = ? AND change_type = ?
			  AND block_id IN (` + qmarks(len(blockIDs)) + `)
			  AND locale IN (` + qmarks(len(locales)) + `)
			GROUP BY block_id, locale)`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query self-reviews: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TargetRef
		var sr platstore.SelfReview
		var at string
		if err := rows.Scan(&ref.BlockID, &ref.Locale, &sr.By, &at, &sr.Text); err != nil {
			return nil, fmt.Errorf("scan self-review: %w", err)
		}
		if sr.At, err = storeutil.ParseStoredTime("created_at", at); err != nil {
			return nil, err
		}
		out[ref] = sr
	}
	return out, rows.Err()
}

// qmarks renders n comma-separated bind placeholders.
func qmarks(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// TargetCredits implements platstore.TargetAuthorStore. This store records no
// edition writers, so no push credits anybody here, and every target has none.
func (s *SQLiteStore) TargetCredits(_ context.Context, _, _ string, _, _ []string) (map[platstore.TargetRef]platstore.TargetCredit, error) {
	return map[platstore.TargetRef]platstore.TargetCredit{}, nil
}

// latestTargetRows is the query, and its arguments, for who answers for the
// current wording of each (block, locale) pair and whether they directed it:
// block_id, locale, who, directed. It decides as the Postgres store does. The
// latest content change decides, unless it names nobody: then the latest
// change that names somebody and holds the same text decides, so storing a
// person's words again leaves them theirs.
func latestTargetRows(projectID, stream string, blockIDs, locales []string) (string, []any) {
	args := []any{projectID, storeutil.DefaultStream(stream)}
	for _, b := range blockIDs {
		args = append(args, b)
	}
	for _, l := range locales {
		args = append(args, l)
	}
	query := `WITH scope AS (
			SELECT id, block_id, locale, text,
				COALESCE(NULLIF(author, ''), directed_by, '') AS who, directed,
				(COALESCE(author, '') <> '' OR COALESCE(directed_by, '') <> '') AS attributed
			FROM block_history
			WHERE project_id = ? AND stream = ?
			  AND change_type IN ('target_added', 'target_modified')
			  AND block_id IN (` + qmarks(len(blockIDs)) + `)
			  AND locale IN (` + qmarks(len(locales)) + `)
		), latest AS (
			SELECT * FROM scope WHERE id IN (SELECT MAX(id) FROM scope GROUP BY block_id, locale)
		), attributed AS (
			SELECT h.* FROM scope h WHERE h.id IN (
				SELECT MAX(s.id) FROM scope s JOIN latest l ON l.block_id = s.block_id AND l.locale = s.locale AND s.text = l.text
				WHERE s.attributed GROUP BY s.block_id, s.locale)
		)
		SELECT l.block_id, l.locale,
			CASE WHEN l.who = '' AND a.who IS NOT NULL THEN a.who ELSE l.who END,
			CASE WHEN l.who = '' AND a.who IS NOT NULL THEN a.directed ELSE l.directed END
		FROM latest l LEFT JOIN attributed a ON a.block_id = l.block_id AND a.locale = l.locale`
	return query, args
}
