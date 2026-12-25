package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// PutItemCheckTally implements platstore.ItemCheckTallyStore.
func (s *PostgresStore) PutItemCheckTally(ctx context.Context, t platstore.ItemCheckTally) error {
	if t.ProjectID == "" || t.ItemID == "" {
		return errors.New("record a check tally: no project or no item")
	}
	stream := t.Stream
	if stream == "" {
		stream = "main"
	}
	at := t.CheckedAt
	if at.IsZero() {
		at = time.Now()
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO item_check_tallies (project_id, stream, item_id, findings, fixable, rules, over_limit, basis, checked_at)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9)
		ON CONFLICT (project_id, stream, item_id) DO UPDATE
		   SET findings = EXCLUDED.findings, fixable = EXCLUDED.fixable, rules = EXCLUDED.rules,
		       over_limit = EXCLUDED.over_limit, basis = EXCLUDED.basis, checked_at = EXCLUDED.checked_at`,
		t.ProjectID, stream, t.ItemID, t.Findings, t.Fixable, platstore.EncodeRuleTallies(t.Rules), nullableInt(t.OverLimit), t.Basis, at.UTC()); err != nil {
		return fmt.Errorf("record the check tally of item %s: %w", t.ItemID, err)
	}
	return nil
}

// ListItemCheckTallies implements platstore.ItemCheckTallyStore.
func (s *PostgresStore) ListItemCheckTallies(ctx context.Context, projectID, stream string) ([]platstore.ItemCheckTally, error) {
	if stream == "" {
		stream = "main"
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT item_id, findings, fixable, rules, over_limit, basis, checked_at
		  FROM item_check_tallies WHERE project_id = $1 AND stream = $2 ORDER BY item_id`, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list the check tallies of project %s: %w", projectID, err)
	}
	defer rows.Close()
	out := []platstore.ItemCheckTally{}
	for rows.Next() {
		t := platstore.ItemCheckTally{ProjectID: projectID, Stream: stream}
		var rules []byte
		var over sql.NullInt64
		if err := rows.Scan(&t.ItemID, &t.Findings, &t.Fixable, &rules, &over, &t.Basis, &t.CheckedAt); err != nil {
			return nil, fmt.Errorf("list the check tallies of project %s: %w", projectID, err)
		}
		t.Rules = platstore.DecodeRuleTallies(rules)
		t.OverLimit = intFromNull(over)
		t.CheckedAt = t.CheckedAt.UTC()
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the check tallies of project %s: %w", projectID, err)
	}
	return out, nil
}

// DeleteItemCheckTally implements platstore.ItemCheckTallyStore.
func (s *PostgresStore) DeleteItemCheckTally(ctx context.Context, projectID, stream, itemID string) error {
	if stream == "" {
		stream = "main"
	}
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM item_check_tallies WHERE project_id = $1 AND stream = $2 AND item_id = $3`,
		projectID, stream, itemID); err != nil {
		return fmt.Errorf("delete the check tally of item %s: %w", itemID, err)
	}
	return nil
}

// ItemSourceDigests implements platstore.ItemSourceDigester. The digests of an
// item's blocks are added up, so that the database reads the rows in any order.
func (s *PostgresStore) ItemSourceDigests(ctx context.Context, projectID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT item_name, count(*) || '.' || sum(hashtextextended(
		         concat_ws(E'\x1f', id, content_hash, source_revision, type, properties), 0)::numeric)
		  FROM blocks WHERE project_id = $1 AND stream = 'main' AND translatable
		 GROUP BY item_name`, projectID)
	if err != nil {
		return nil, fmt.Errorf("digest the texts of project %s: %w", projectID, err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var item, digest string
		if err := rows.Scan(&item, &digest); err != nil {
			return nil, fmt.Errorf("digest the texts of project %s: %w", projectID, err)
		}
		out[item] = digest
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("digest the texts of project %s: %w", projectID, err)
	}
	return out, nil
}

var (
	_ platstore.ItemCheckTallyStore = (*PostgresStore)(nil)
	_ platstore.ItemSourceDigester  = (*PostgresStore)(nil)
)

// nullableInt writes a count that may be unknown: NULL for nil.
func nullableInt(n *int) any {
	if n == nil {
		return nil
	}
	return int64(*n)
}

// intFromNull reads a count that may be unknown.
func intFromNull(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}
