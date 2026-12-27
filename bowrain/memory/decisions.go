package memory

import (
	"context"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/model"
	fw "github.com/neokapi/neokapi/memory"
)

// PostgresStore keeps the review history of its pairs.
var _ fw.DecisionHistory = (*PostgresStore)(nil)

// pgInsertDecision records one decision; a repeat of the same decision
// matches the primary key and changes nothing.
const pgInsertDecision = `INSERT INTO memory_entry_decisions
	(workspace_id, entry_id, locale, unit, action, decided_by, decided_at, note, reasons, item_path, project_id, pair_hash, imported, recorded_by)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11, $12, $13, $14)
	ON CONFLICT DO NOTHING`

// RecordDecision appends d to the history of entryID.
func (tm *PostgresStore) RecordDecision(ctx context.Context, entryID string, d fw.Decision) (bool, error) {
	return tm.insertDecision(ctx, tm.db, entryID, d)
}

func (tm *PostgresStore) recordDecisions(ctx context.Context, r storage.Runner, entryID string, ds []fw.Decision) error {
	for _, d := range ds {
		if _, err := tm.insertDecision(ctx, r, entryID, d); err != nil {
			return err
		}
	}
	return nil
}

func (tm *PostgresStore) insertDecision(ctx context.Context, r storage.Runner, entryID string, d fw.Decision) (bool, error) {
	if entryID == "" {
		return false, fw.ErrEntryIDRequired
	}
	if d.Action != fw.DecisionApproved && d.Action != fw.DecisionRejected {
		return false, fmt.Errorf("decision action %q: expected %q or %q", d.Action, fw.DecisionApproved, fw.DecisionRejected)
	}
	if d.DecidedAt.IsZero() {
		return false, errors.New("decision without a time")
	}
	if d.PairHash == "" {
		return false, errors.New("decision without a pair hash")
	}
	reasons, err := fw.EncodeReasons(d.Reasons)
	if err != nil {
		return false, err
	}
	res, err := r.ExecContext(ctx, pgInsertDecision,
		tm.workspaceID, entryID, string(model.NormalizeLocale(d.Locale)), d.Unit, d.Action, d.DecidedBy,
		fw.DecisionTime(d.DecidedAt), d.Note, reasons, d.ItemPath, d.ProjectID,
		d.PairHash, d.Imported, d.RecordedBy)
	if err != nil {
		return false, fmt.Errorf("insert decision: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("insert decision: %w", err)
	}
	return n > 0, nil
}

// Decisions returns the history of entryID, oldest first.
func (tm *PostgresStore) Decisions(ctx context.Context, entryID string) ([]fw.Decision, error) {
	by, err := tm.loadDecisions(ctx, []string{entryID})
	if err != nil {
		return nil, err
	}
	return by[entryID], nil
}

// attachDecisions fills each entry's history with the decisions that judged
// the pair it holds now.
func (tm *PostgresStore) attachDecisions(ctx context.Context, entries []fw.Entry) error {
	ids := make([]string, len(entries))
	for i := range entries {
		ids[i] = entries[i].ID
	}
	by, err := tm.loadDecisions(ctx, ids)
	if err != nil {
		return err
	}
	for i := range entries {
		entries[i].Decisions = fw.MatchingDecisions(&entries[i], by[entries[i].ID])
	}
	return nil
}

// loadDecisions reads the histories of ids, each oldest first.
func (tm *PostgresStore) loadDecisions(ctx context.Context, ids []string) (map[string][]fw.Decision, error) {
	out := map[string][]fw.Decision{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tm.db.QueryContext(ctx, `SELECT entry_id, locale, unit, action, decided_by, decided_at, note, reasons, item_path, project_id, pair_hash, imported, recorded_by
		FROM memory_entry_decisions WHERE workspace_id = $1 AND entry_id = ANY($2)
		ORDER BY entry_id, decided_at, action, imported`, tm.workspaceID, ids)
	if err != nil {
		return nil, fmt.Errorf("load decisions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			eid, locale string
			reasons     []byte
			d           fw.Decision
		)
		if err := rows.Scan(&eid, &locale, &d.Unit, &d.Action, &d.DecidedBy, &d.DecidedAt, &d.Note, &reasons, &d.ItemPath, &d.ProjectID,
			&d.PairHash, &d.Imported, &d.RecordedBy); err != nil {
			return nil, fmt.Errorf("scan decision: %w", err)
		}
		d.Locale = model.LocaleID(locale)
		d.DecidedAt = d.DecidedAt.UTC()
		if d.Reasons, err = fw.DecodeReasons(reasons); err != nil {
			return nil, err
		}
		out[eid] = append(out[eid], d)
	}
	return out, rows.Err()
}
