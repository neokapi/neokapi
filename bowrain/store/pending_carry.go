package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

var _ platstore.PendingCarryStore = (*PostgresStore)(nil)

const pendingCarryColumns = `project_id, overlay, item_name, unit, variant, revision, source_revision,
	review_state, status, note, reviewed_by, reviewed_at, held_at`

// HoldPendingCarries implements platstore.PendingCarryStore.
func (s *PostgresStore) HoldPendingCarries(ctx context.Context, carries []platstore.PendingCarry) error {
	if len(carries) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range carries {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO overlay_pending_carries (`+pendingCarryColumns+`)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, now())
			 ON CONFLICT (project_id, item_name, unit, variant) DO UPDATE SET
				overlay = EXCLUDED.overlay, revision = EXCLUDED.revision,
				source_revision = EXCLUDED.source_revision, review_state = EXCLUDED.review_state,
				status = EXCLUDED.status, note = EXCLUDED.note, reviewed_by = EXCLUDED.reviewed_by,
				reviewed_at = EXCLUDED.reviewed_at, held_at = EXCLUDED.held_at, claimed_until = NULL`,
			c.ProjectID, c.Overlay, c.ItemName, c.Unit, c.Variant, c.Revision, c.SourceRevision,
			c.ReviewState, c.Status, c.Note, c.ReviewedBy, c.ReviewedAt); err != nil {
			return fmt.Errorf("hold a pending carry for %s/%s: %w", c.ItemName, c.Unit, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit pending carries: %w", err)
	}
	return nil
}

// PendingCarries implements platstore.PendingCarryStore.
func (s *PostgresStore) PendingCarries(ctx context.Context, projectID string, limit int) ([]platstore.PendingCarry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+pendingCarryColumns+` FROM overlay_pending_carries
		 WHERE project_id = $1 ORDER BY held_at, item_name, unit, variant LIMIT $2`,
		projectID, limit)
	if err != nil {
		return nil, fmt.Errorf("list pending carries: %w", err)
	}
	return scanPendingCarries(rows)
}

// PendingCarryProjects implements platstore.PendingCarryStore.
func (s *PostgresStore) PendingCarryProjects(ctx context.Context, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT project_id FROM overlay_pending_carries
		 GROUP BY project_id ORDER BY MIN(held_at) LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("list projects with pending carries: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan a project with pending carries: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ClaimPendingCarries implements platstore.PendingCarryStore. The rows are
// locked as they are chosen and a row another claim has locked is skipped,
// so two concurrent claims never return one row.
func (s *PostgresStore) ClaimPendingCarries(ctx context.Context, projectID string, limit int, lease time.Duration) ([]platstore.PendingCarry, error) {
	rows, err := s.db.QueryContext(ctx,
		`UPDATE overlay_pending_carries p SET claimed_until = now() + make_interval(secs => $3)
		 FROM (SELECT project_id, item_name, unit, variant FROM overlay_pending_carries
		       WHERE project_id = $1 AND (claimed_until IS NULL OR claimed_until < now())
		       ORDER BY held_at, item_name, unit, variant LIMIT $2
		       FOR UPDATE SKIP LOCKED) c
		 WHERE p.project_id = c.project_id AND p.item_name = c.item_name
		   AND p.unit = c.unit AND p.variant = c.variant
		 RETURNING `+qualified("p", pendingCarryColumns),
		projectID, limit, lease.Seconds())
	if err != nil {
		return nil, fmt.Errorf("claim pending carries: %w", err)
	}
	return scanPendingCarries(rows)
}

// StandingPendingCarries implements platstore.PendingCarryStore.
func (s *PostgresStore) StandingPendingCarries(ctx context.Context, carries []platstore.PendingCarry) ([]platstore.PendingCarry, error) {
	if len(carries) == 0 {
		return nil, nil
	}
	n := len(carries)
	projects, items, units, variants := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	held := make([]time.Time, n)
	for i, c := range carries {
		projects[i], items[i], units[i], variants[i], held[i] = c.ProjectID, c.ItemName, c.Unit, c.Variant, c.HeldAt
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+qualified("p", pendingCarryColumns)+`
		 FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::timestamptz[]) AS c(project_id, item_name, unit, variant, held_at)
		 JOIN overlay_pending_carries p ON p.project_id = c.project_id AND p.item_name = c.item_name
		   AND p.unit = c.unit AND p.variant = c.variant AND p.held_at = c.held_at`,
		projects, items, units, variants, held)
	if err != nil {
		return nil, fmt.Errorf("read which pending carries still stand: %w", err)
	}
	return scanPendingCarries(rows)
}

// SettlePendingCarries implements platstore.PendingCarryStore.
func (s *PostgresStore) SettlePendingCarries(ctx context.Context, carries []platstore.PendingCarry) error {
	for _, c := range carries {
		if _, err := s.db.ExecContext(ctx,
			`DELETE FROM overlay_pending_carries
			 WHERE project_id = $1 AND item_name = $2 AND unit = $3 AND variant = $4 AND held_at = $5`,
			c.ProjectID, c.ItemName, c.Unit, c.Variant, c.HeldAt); err != nil {
			return fmt.Errorf("settle a pending carry for %s/%s: %w", c.ItemName, c.Unit, err)
		}
	}
	return nil
}

// ReleasePendingCarries implements platstore.PendingCarryStore.
func (s *PostgresStore) ReleasePendingCarries(ctx context.Context, carries []platstore.PendingCarry) error {
	for _, c := range carries {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE overlay_pending_carries SET claimed_until = NULL
			 WHERE project_id = $1 AND item_name = $2 AND unit = $3 AND variant = $4 AND held_at = $5`,
			c.ProjectID, c.ItemName, c.Unit, c.Variant, c.HeldAt); err != nil {
			return fmt.Errorf("release a pending carry for %s/%s: %w", c.ItemName, c.Unit, err)
		}
	}
	return nil
}

// qualified prefixes each column of a comma-separated list with a table
// alias.
func qualified(alias, columns string) string {
	parts := strings.Split(columns, ",")
	for i, p := range parts {
		parts[i] = alias + "." + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}

// ExpirePendingCarries implements platstore.PendingCarryStore.
func (s *PostgresStore) ExpirePendingCarries(ctx context.Context, olderThan time.Duration, limit int) ([]platstore.PendingCarry, error) {
	rows, err := s.db.QueryContext(ctx,
		`DELETE FROM overlay_pending_carries p
		 USING (SELECT project_id, item_name, unit, variant FROM overlay_pending_carries
		        WHERE held_at < now() - make_interval(secs => $1)
		        ORDER BY held_at LIMIT $2
		        FOR UPDATE SKIP LOCKED) e
		 WHERE p.project_id = e.project_id AND p.item_name = e.item_name
		   AND p.unit = e.unit AND p.variant = e.variant
		 RETURNING `+qualified("p", pendingCarryColumns),
		olderThan.Seconds(), limit)
	if err != nil {
		return nil, fmt.Errorf("expire pending carries: %w", err)
	}
	return scanPendingCarries(rows)
}

func scanPendingCarries(rows *sql.Rows) ([]platstore.PendingCarry, error) {
	defer rows.Close()
	var out []platstore.PendingCarry
	for rows.Next() {
		var c platstore.PendingCarry
		if err := rows.Scan(&c.ProjectID, &c.Overlay, &c.ItemName, &c.Unit, &c.Variant, &c.Revision,
			&c.SourceRevision, &c.ReviewState, &c.Status, &c.Note, &c.ReviewedBy, &c.ReviewedAt, &c.HeldAt); err != nil {
			return nil, fmt.Errorf("scan a pending carry: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
