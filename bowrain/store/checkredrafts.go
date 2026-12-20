package store

import (
	"context"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

var _ platstore.CheckRedraftLedger = (*PostgresStore)(nil)

// RecordCheckRedrafts implements platstore.CheckRedraftLedger.
func (s *PostgresStore) RecordCheckRedrafts(ctx context.Context, projectID, stream string, rows []platstore.CheckRedraft) error {
	if len(rows) == 0 {
		return nil
	}
	stream = storeutil.DefaultStream(stream)
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record check redrafts: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, r := range rows {
		if r.ItemName == "" || r.Unit == "" || r.Variant == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM check_redrafts
			 WHERE project_id=$1 AND stream=$2 AND item_name=$3 AND unit=$4 AND variant=$5 AND basis <> $6`,
			projectID, stream, r.ItemName, r.Unit, r.Variant, r.Basis); err != nil {
			return fmt.Errorf("record check redraft %s/%s: %w", r.Unit, r.Variant, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO check_redrafts (project_id, stream, item_name, unit, variant, basis, state, failed_check, message, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			 ON CONFLICT (project_id, stream, item_name, unit, variant, basis) DO UPDATE SET
				state = excluded.state, failed_check = excluded.failed_check,
				message = excluded.message, updated_at = excluded.updated_at`,
			projectID, stream, r.ItemName, r.Unit, r.Variant, r.Basis, r.State, r.Check, r.Message, now); err != nil {
			return fmt.Errorf("record check redraft %s/%s: %w", r.Unit, r.Variant, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record check redrafts: %w", err)
	}
	return nil
}

// ListCheckRedrafts implements platstore.CheckRedraftLedger.
func (s *PostgresStore) ListCheckRedrafts(ctx context.Context, projectID, stream, itemName string) ([]platstore.CheckRedraft, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, unit, variant, basis, state, failed_check, message
		 FROM check_redrafts WHERE project_id=$1 AND stream=$2 AND ($3 = '' OR item_name = $3)
		 ORDER BY item_name, unit, variant`,
		projectID, storeutil.DefaultStream(stream), itemName)
	if err != nil {
		return nil, fmt.Errorf("list check redrafts: %w", err)
	}
	defer rows.Close()
	var out []platstore.CheckRedraft
	for rows.Next() {
		var r platstore.CheckRedraft
		if err := rows.Scan(&r.ItemName, &r.Unit, &r.Variant, &r.Basis, &r.State, &r.Check, &r.Message); err != nil {
			return nil, fmt.Errorf("scan check redraft: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
