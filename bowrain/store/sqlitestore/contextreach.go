package sqlitestore

import (
	"context"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
)

// ContextReach implements platstore.ContextReachStore.
func (s *SQLiteStore) ContextReach(ctx context.Context, projectID, stream string) ([]platstore.ContextReach, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT item_kind, item_profile, item_id, words_digest, blocks, counted_at
		  FROM context_reach WHERE project_id = ? AND stream = ?`, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("read the context reach of project %s: %w", projectID, err)
	}
	defer rows.Close()
	var out []platstore.ContextReach
	for rows.Next() {
		var r platstore.ContextReach
		var kind, at string
		if err := rows.Scan(&kind, &r.Item.Profile, &r.Item.ID, &r.WordsDigest, &r.Blocks, &at); err != nil {
			return nil, fmt.Errorf("read the context reach of project %s: %w", projectID, err)
		}
		r.Item.Kind = contextop.ItemKind(kind)
		if r.CountedAt, err = time.Parse(sessionTime, at); err != nil {
			return nil, fmt.Errorf("context reach of project %s, stream %s, item %s: parse counted_at: %w", projectID, stream, r.Item.ID, err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PutContextReach implements platstore.ContextReachStore. Every row is
// written in one transaction, so a reader sees a recount whole or not at all.
func (s *SQLiteStore) PutContextReach(ctx context.Context, projectID, stream string, rows []platstore.ContextReach) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record the context reach of project %s: %w", projectID, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO context_reach (project_id, stream, item_kind, item_profile, item_id, words_digest, blocks, counted_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (project_id, stream, item_kind, item_profile, item_id)
			DO UPDATE SET words_digest = excluded.words_digest, blocks = excluded.blocks, counted_at = excluded.counted_at`,
			projectID, stream, string(r.Item.Kind), r.Item.Profile, r.Item.ID, r.WordsDigest, r.Blocks, sessionStamp(r.CountedAt)); err != nil {
			return fmt.Errorf("record the context reach of project %s: %w", projectID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record the context reach of project %s: %w", projectID, err)
	}
	return nil
}
