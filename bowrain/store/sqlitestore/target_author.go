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

// LastTargetAuthors returns the last attributed author of each (block, locale)
// target: the newest content-change row per pair, found in one query rather
// than one per block.
//
// This store writes no author on a target change (recordTargetHistory passes an
// empty one), so today it reports nobody and every target reads as
// machine-authored. The query still answers what the history holds, and it
// starts reporting the moment a write carries an acting user.
func (s *SQLiteStore) LastTargetAuthors(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]string, error) {
	out := map[platstore.TargetRef]string{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	args := []any{projectID, storeutil.DefaultStream(stream)}
	for _, b := range blockIDs {
		args = append(args, b)
	}
	for _, l := range locales {
		args = append(args, l)
	}

	query := `SELECT block_id, locale, COALESCE(NULLIF(author, ''), directed_by) FROM block_history WHERE id IN (
			SELECT MAX(id) FROM block_history
			WHERE project_id = ? AND stream = ?
			  AND change_type IN ('target_added', 'target_modified')
			  AND (author <> '' OR directed_by <> '')
			  AND block_id IN (` + qmarks(len(blockIDs)) + `)
			  AND locale IN (` + qmarks(len(locales)) + `)
			GROUP BY block_id, locale)`

	rows, err := s.db.QueryContext(ctx, query, args...)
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
		out[ref] = author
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
	args := []any{projectID, storeutil.DefaultStream(stream)}
	for _, b := range blockIDs {
		args = append(args, b)
	}
	for _, l := range locales {
		args = append(args, l)
	}
	query := `SELECT block_id, locale, (origin IN ('agent', 'ai') OR author = '') FROM block_history WHERE id IN (
			SELECT MAX(id) FROM block_history
			WHERE project_id = ? AND stream = ?
			  AND change_type IN ('target_added', 'target_modified')
			  AND (author <> '' OR directed_by <> '')
			  AND block_id IN (` + qmarks(len(blockIDs)) + `)
			  AND locale IN (` + qmarks(len(locales)) + `)
			GROUP BY block_id, locale)`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query directed targets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TargetRef
		var directed bool
		if err := rows.Scan(&ref.BlockID, &ref.Locale, &directed); err != nil {
			return nil, fmt.Errorf("scan directed target: %w", err)
		}
		out[ref] = directed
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
