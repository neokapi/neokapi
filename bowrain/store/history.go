package store

import (
	"context"
	"encoding/json"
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

// recordTargetHistoryPg appends history for changed targets within the
// store-blocks transaction. Prior content supports per-edit rollback. author
// remains empty here; audit_log records the user through block.updated.
//
// Use the transaction's process timestamp, now, rather than database NOW().
// ComputePointInTimeReverts compares history with versions.created_at and
// change_log.logged_at, which use the process clock. Mixing clocks could exclude
// required reverts or revert content older than the selected version.
func recordTargetHistoryPg(ctx context.Context, tx Runner, projectID, stream, blockID string, oldText map[string]string, b *model.Block, now time.Time) error {
	cc := ChangeContextFromContext(ctx)
	if platstore.AnonymousImport(ctx) {
		cc.Actor, cc.ActorRole = "", "" // a fetch's translations are nobody's
	}
	// A tool's write is nobody's by hand: the member who started the tool
	// directed it.
	author, directedBy, directed := cc.Actor, "", false
	if platstore.ToolWrite(ctx) && cc.Actor != "" {
		author, directedBy, directed = "", cc.Actor, true
	}
	src := b.EditionKeyOf(model.EditionKey{})
	for key, nt := range b.EachEdition {
		if key == src {
			continue
		}
		variant := VariantKeyText(key)
		newText := model.RunsText(nt.Runs)
		prev := oldText[variant]
		if newText == prev {
			continue
		}
		changeType := HistoryTargetModified
		if prev == "" {
			changeType = HistoryTargetAdded
		}
		coded := ""
		if len(nt.Runs) > 0 {
			if b, err := json.Marshal(nt.Runs); err == nil {
				coded = string(b)
			}
		}
		// The derivation the edition carries, so the history keeps the source
		// each revision of the translation was made from.
		basisFrom, basis, err := derivationColumns(nt.Derived)
		if err != nil {
			return fmt.Errorf("encode the basis of %s/%s: %w", blockID, variant, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO block_history
				(project_id, stream, block_id, locale, change_type, text, coded_text, origin, author, directed_by, directed, actor_role, edit_reason, correlation_id, basis, basis_from, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`,
			projectID, stream, blockID, variant, changeType, newText, coded, originText(nt.Origin),
			author, directedBy, directed || directedOrigin(nt.Origin), cc.ActorRole, cc.Reason, cc.CorrelationID, basis, basisFrom, now); err != nil {
			return fmt.Errorf("record block history for %s/%s: %w", blockID, variant, err)
		}
	}
	return nil
}

// replacedSource is a source wording a write replaced: the source_json of a block.
type replacedSource struct{ blockID, json string }

// recordReplacedSources keeps the wordings a write replaced in the block history,
// which goes with its block. It takes one statement for a thousand of them, and now
// for the reason recordTargetHistoryPg does.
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
