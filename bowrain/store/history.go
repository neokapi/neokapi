package store

import (
	"context"
	"fmt"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

// loadOldTargetText batch-loads the current target text for a set of blocks,
// keyed by block ID then variant text. Used before an upsert to detect target
// changes for block_history.
func loadOldTargetText(ctx context.Context, tx Runner, projectID, stream string, blockIDs []string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	if len(blockIDs) == 0 {
		return out, nil
	}
	rows, err := tx.QueryContext(ctx, sqlListTranslationTextByBlocks("pg", len(blockIDs)),
		append([]any{projectID, stream}, anyStrings(blockIDs)...)...)
	if err != nil {
		return nil, fmt.Errorf("load old target text: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var bid, variant, text string
		if err := rows.Scan(&bid, &variant, &text); err != nil {
			return nil, fmt.Errorf("scan old target text: %w", err)
		}
		if out[bid] == nil {
			out[bid] = map[string]string{}
		}
		out[bid][variant] = text
	}
	return out, rows.Err()
}

// originText renders a target Origin to the short label stored in
// block_history.origin (e.g. "human", "mt", "ai", "memory").
func originText(o model.Origin) string {
	return o.Kind
}

// directedOrigin reports whether an agent or a model wrote a translation, so
// the member a history row names directed it rather than wrote it by hand.
func directedOrigin(o model.Origin) bool {
	return o.Kind == model.OriginAgent || o.Kind == model.OriginAI
}

func sqlListTranslationTextByBlocks(dialect string, nblocks int) string {
	return `SELECT block_id, locale, text FROM translations
		WHERE project_id = ` + placeholder(dialect, 1) + ` AND stream = ` + placeholder(dialect, 2) + `
		AND block_id IN (` + placeholderList(dialect, 3, nblocks) + `)`
}

// historyContext is the change context that the history of a write records.
func historyContext(ctx context.Context) ChangeContext {
	cc := ChangeContextFromContext(ctx)
	if platstore.AnonymousImport(ctx) {
		cc.Actor, cc.ActorRole = "", "" // a fetch's translations are nobody's
	}
	return cc
}

// replacedSource is a source wording a write replaced: the source_json of a block.
type replacedSource struct{ blockID, json string }

// recordReplacedSources keeps the wordings a write replaced in the block history,
// which goes with its block. It takes one statement for a thousand of them, and now
// for the reason blockWrites.targetHistory does.
func recordReplacedSources(ctx context.Context, tx Runner, projectID, stream string, replaced []replacedSource, now time.Time) error {
	for part := range slices.Chunk(replaced, 1000) {
		ids, texts := make([]string, len(part)), make([]string, len(part))
		for i, r := range part {
			ids[i], texts[i] = r.blockID, r.json
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO block_history (project_id, stream, block_id, locale, change_type, coded_text, correlation_id, created_at)
			 SELECT $1, $2, r.block_id, '', '`+historySourceReplaced+`', r.source, $3, $4
			 FROM unnest($5::text[], $6::text[]) WITH ORDINALITY AS r(block_id, source, n) ORDER BY r.n`,
			projectID, stream, ChangeContextFromContext(ctx).CorrelationID, now, ids, texts); err != nil {
			return fmt.Errorf("keep the source wordings a write replaced: %w", err)
		}
	}
	return nil
}

// GetBlockHistory returns history entries for a block in a specific locale.
func (s *PostgresStore) GetBlockHistory(ctx context.Context, projectID, stream, blockID string, locale string, limit int) ([]platstore.BlockHistoryEntry, error) {
	if limit <= 0 || limit > MaxHistoryEntries {
		limit = MaxHistoryEntries
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT id, change_type, text, coded_text, origin, author, actor_role, edit_reason, correlation_id, basis, basis_from, created_at
		 FROM block_history
		 WHERE project_id = $1 AND stream = ANY($2) AND block_id = $3 AND locale = $4
		 ORDER BY id DESC
		 LIMIT $5`,
		projectID, historyStreams(stream), blockID, locale, limit)
	if err != nil {
		return nil, fmt.Errorf("query block history: %w", err)
	}
	defer rows.Close()

	var entries []platstore.BlockHistoryEntry
	for rows.Next() {
		var e platstore.BlockHistoryEntry
		if err := rows.Scan(&e.Seq, &e.ChangeType, &e.Text, &e.Coded, &e.Origin, &e.Author,
			&e.ActorRole, &e.EditReason, &e.CorrelationID, &e.Basis, &e.BasisFrom, &e.Timestamp); err != nil {
			return nil, fmt.Errorf("scan block history entry: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate block history: %w", err)
	}

	if entries == nil {
		entries = []platstore.BlockHistoryEntry{}
	}
	return entries, nil
}

// MaxEditionHistoryRows bounds a read of one edition's content history.
const MaxEditionHistoryRows = 1000

var _ platstore.EditionHistoryStore = (*PostgresStore)(nil)

// EditionHistory returns the rows that changed the content of one translation
// of a block, most recent first and at most limit of them
// (platstore.EditionHistoryStore). A limit outside 1..MaxEditionHistoryRows
// reads MaxEditionHistoryRows.
func (s *PostgresStore) EditionHistory(ctx context.Context, projectID, stream, blockID, variant string, limit int) ([]platstore.BlockHistoryEntry, error) {
	if limit <= 0 || limit > MaxEditionHistoryRows {
		limit = MaxEditionHistoryRows
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, change_type, text, coded_text, origin, author, actor_role, edit_reason, correlation_id, basis, basis_from, created_at
		 FROM block_history
		 WHERE project_id = $1 AND stream = ANY($2) AND block_id = $3 AND locale = $4
		   AND change_type IN `+contentHistoryTypes+`
		 ORDER BY id DESC
		 LIMIT $5`,
		projectID, historyStreams(stream), blockID, variant, limit)
	if err != nil {
		return nil, fmt.Errorf("query edition history: %w", err)
	}
	defer rows.Close()
	entries := []platstore.BlockHistoryEntry{}
	for rows.Next() {
		var e platstore.BlockHistoryEntry
		if err := rows.Scan(&e.Seq, &e.ChangeType, &e.Text, &e.Coded, &e.Origin, &e.Author,
			&e.ActorRole, &e.EditReason, &e.CorrelationID, &e.Basis, &e.BasisFrom, &e.Timestamp); err != nil {
			return nil, fmt.Errorf("scan edition history entry: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate edition history: %w", err)
	}
	return entries, nil
}
