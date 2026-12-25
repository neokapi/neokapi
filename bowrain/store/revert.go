package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// The block_history change types that record a target's content: added,
// rewritten, or removed. A history row of any other type (a decision, a
// projection the ledger settled) records no content and restores none.
const (
	HistoryTargetAdded    = "target_added"
	HistoryTargetModified = "target_modified"
	HistoryTargetRemoved  = "target_removed"
)

// historySourceReplaced is the block_history change type of a source wording that a
// write replaced. The row holds the earlier wording, under no locale and naming
// nobody. The wording a write left is the one the next such row holds, or the
// block's own.
const historySourceReplaced = "source_replaced"

// contentHistoryTypes is the SQL list of the content change types.
const contentHistoryTypes = `('` + HistoryTargetAdded + `','` + HistoryTargetModified + `','` + HistoryTargetRemoved + `')`

// IsContentHistory reports whether a block_history change type records a
// target's content.
func IsContentHistory(changeType string) bool {
	switch changeType {
	case HistoryTargetAdded, HistoryTargetModified, HistoryTargetRemoved:
		return true
	}
	return false
}

// TargetRevert describes how to restore one (block, locale) target to the value
// it held before a batch (correlation) of changes.
type TargetRevert struct {
	BlockID string
	Locale  string
	Text    string // prior text to restore (empty when Clear)
	Coded   string // prior coded runs JSON, if any
	Clear   bool   // the target did not exist before: the revert removes it
}

// priorContentSQL reads, for each (block, locale) of the pairs subquery (the
// first %s), the last content row the bound (the second %s) admits, and
// whether the target existed then: a pair with no such row, or whose last row
// is a removal, did not.
const priorContentSQL = `SELECT b.block_id, b.locale, COALESCE(p.text, ''), COALESCE(p.coded_text, ''),
	   p.change_type IS NULL OR p.change_type = '` + HistoryTargetRemoved + `' AS clear
	 FROM (%s) b
	 LEFT JOIN LATERAL (
	   SELECT h.text, h.coded_text, h.change_type FROM block_history h
	   WHERE h.project_id=$1 AND h.stream=$2 AND h.block_id=b.block_id AND h.locale=b.locale
	     AND h.change_type IN ` + contentHistoryTypes + ` AND %s
	   ORDER BY h.id DESC LIMIT 1) p ON TRUE`

// ComputeBatchReverts returns, for every (block, locale) target whose content
// changed under a correlation id (a push/import/request batch), the value it
// had immediately before that batch: what reverting the batch should restore.
// A target that did not exist before the batch has Clear=true. This is
// read-only; callers apply the reverts through the change service so the
// revert is itself recorded in history.
func (s *PostgresStore) ComputeBatchReverts(ctx context.Context, projectID, stream, correlationID string) ([]TargetRevert, error) {
	stream = storeutil.DefaultStream(stream)
	if correlationID == "" {
		return nil, errors.New("correlation_id is required")
	}
	pairs := `SELECT block_id, locale, MIN(id) AS first_id FROM block_history
		WHERE project_id=$1 AND stream=$2 AND correlation_id=$3 AND change_type IN ` + contentHistoryTypes + `
		GROUP BY block_id, locale`
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(priorContentSQL, pairs, "h.id < b.first_id"),
		projectID, stream, correlationID)
	if err != nil {
		return nil, fmt.Errorf("compute batch reverts: %w", err)
	}
	return scanReverts(rows)
}

// ComputePointInTimeReverts returns, for every (block, locale) whose content
// changed after the cutoff, the value it held as of the cutoff: what restoring
// the stream to that point should set. A target that did not exist at the
// cutoff gets Clear=true. Targets unchanged since the cutoff are not returned
// (already correct). Read-only; callers apply them through the change service
// so the restore is recorded.
func (s *PostgresStore) ComputePointInTimeReverts(ctx context.Context, projectID, stream string, cutoff time.Time) ([]TargetRevert, error) {
	stream = storeutil.DefaultStream(stream)
	pairs := `SELECT DISTINCT block_id, locale FROM block_history
		WHERE project_id=$1 AND stream=$2 AND created_at > $3 AND change_type IN ` + contentHistoryTypes
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(priorContentSQL, pairs, "h.created_at <= $3"),
		projectID, stream, cutoff)
	if err != nil {
		return nil, fmt.Errorf("compute point-in-time reverts: %w", err)
	}
	return scanReverts(rows)
}

func scanReverts(rows *sql.Rows) ([]TargetRevert, error) {
	defer rows.Close()
	var out []TargetRevert
	for rows.Next() {
		var r TargetRevert
		if err := rows.Scan(&r.BlockID, &r.Locale, &r.Text, &r.Coded, &r.Clear); err != nil {
			return nil, fmt.Errorf("scan revert: %w", err)
		}
		if r.Clear {
			r.Text, r.Coded = "", ""
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CursorTime returns the timestamp of the latest change at or before a change_log
// cursor — the moment the stream was in the state identified by that cursor.
func (s *PostgresStore) CursorTime(ctx context.Context, projectID, stream string, cursor int64) (time.Time, error) {
	stream = storeutil.DefaultStream(stream)
	var t time.Time
	err := s.db.QueryRowContext(ctx,
		`SELECT logged_at FROM change_log WHERE project_id=$1 AND stream=$2 AND seq <= $3 ORDER BY seq DESC LIMIT 1`,
		projectID, stream, cursor).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, refusal.Newf("cursor %d has no corresponding change", cursor)
	}
	return t, err
}

// VersionTime returns the creation time of a named version.
func (s *PostgresStore) VersionTime(ctx context.Context, projectID, versionID string) (time.Time, error) {
	var t time.Time
	err := s.db.QueryRowContext(ctx,
		`SELECT created_at FROM versions WHERE id=$1 AND project_id=$2`, versionID, projectID).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, refusal.Newf("version %s not found", versionID)
	}
	return t, err
}
