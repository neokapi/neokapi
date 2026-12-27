package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/model"
)

// SQLiteStore keeps the review history of its pairs.
var _ DecisionHistory = (*SQLiteStore)(nil)

// sqliteInsertDecision records one decision; a repeat of the same decision
// matches the primary key and changes nothing.
const sqliteInsertDecision = `INSERT INTO memory_entry_decisions
	(entry_id, locale, unit, action, decided_by, decided_at, note, reasons, item_path, project_id, pair_hash, imported, recorded_by)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT DO NOTHING`

// decisionExecer is a transaction, a prepared statement's owner or the
// database: whatever runs the insert.
type decisionExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// stmtExecer runs a prepared statement through the decisionExecer shape.
type stmtExecer struct{ st *sql.Stmt }

func (s stmtExecer) ExecContext(ctx context.Context, _ string, args ...any) (sql.Result, error) {
	return s.st.ExecContext(ctx, args...)
}

// recordDecisions records ds against entryID. An entry write passes
// ImportedDecisions, never the entry's own list.
func recordDecisions(ctx context.Context, ex decisionExecer, entryID string, ds []Decision) error {
	for _, d := range ds {
		if _, err := insertDecision(ctx, ex, entryID, d); err != nil {
			return err
		}
	}
	return nil
}

func insertDecision(ctx context.Context, ex decisionExecer, entryID string, d Decision) (bool, error) {
	if entryID == "" {
		return false, ErrEntryIDRequired
	}
	args, err := decisionArgs(d)
	if err != nil {
		return false, err
	}
	res, err := ex.ExecContext(ctx, sqliteInsertDecision, append([]any{entryID}, args...)...)
	if err != nil {
		return false, fmt.Errorf("insert decision: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("insert decision: %w", err)
	}
	return n > 0, nil
}

// decisionArgs renders d after the entry id, in sqliteInsertDecision's order.
func decisionArgs(d Decision) ([]any, error) {
	if d.Action != DecisionApproved && d.Action != DecisionRejected {
		return nil, fmt.Errorf("decision action %q: expected %q or %q", d.Action, DecisionApproved, DecisionRejected)
	}
	if d.DecidedAt.IsZero() {
		return nil, errors.New("decision without a time")
	}
	if d.PairHash == "" {
		return nil, errors.New("decision without a pair hash")
	}
	reasons, err := EncodeReasons(d.Reasons)
	if err != nil {
		return nil, err
	}
	return []any{
		string(model.NormalizeLocale(d.Locale)), d.Unit, d.Action, d.DecidedBy,
		DecisionTime(d.DecidedAt).Format(decisionTimeLayout), d.Note, reasons, d.ItemPath, d.ProjectID,
		d.PairHash, d.Imported, d.RecordedBy,
	}, nil
}

// decisionTimeLayout is fixed-width UTC, so the text column sorts in time
// order.
const decisionTimeLayout = "2006-01-02T15:04:05.000000Z"

// DecisionTime is the instant a store keeps for a decision: UTC, to the
// microsecond, which is what PostgreSQL holds. Both stores key a decision by
// it, so the same decision is the same row in either.
func DecisionTime(t time.Time) time.Time {
	return t.UTC().Truncate(time.Microsecond)
}

// EncodeReasons renders reason codes as the JSON array both stores keep.
func EncodeReasons(reasons []string) (string, error) {
	if len(reasons) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(reasons)
	if err != nil {
		return "", fmt.Errorf("encode decision reasons: %w", err)
	}
	return string(b), nil
}

// DecodeReasons reads the JSON array of reason codes a store keeps.
func DecodeReasons(raw []byte) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode decision reasons: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// RecordDecision appends d to the history of entryID.
func (tm *SQLiteStore) RecordDecision(ctx context.Context, entryID string, d Decision) (bool, error) {
	return insertDecision(ctx, tm.db, entryID, d)
}

// Decisions returns the history of entryID, oldest first.
func (tm *SQLiteStore) Decisions(ctx context.Context, entryID string) ([]Decision, error) {
	by, err := tm.loadDecisions(ctx, []string{entryID})
	if err != nil {
		return nil, err
	}
	return by[entryID], nil
}

// loadDecisions reads the histories of ids, each oldest first.
func (tm *SQLiteStore) loadDecisions(ctx context.Context, ids []string) (map[string][]Decision, error) {
	out := map[string][]Decision{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := tm.db.QueryContext(ctx, `SELECT entry_id, locale, unit, action, decided_by, decided_at, note, reasons, item_path, project_id, pair_hash, imported, recorded_by
		FROM memory_entry_decisions WHERE entry_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`)
		ORDER BY entry_id, decided_at, action, imported`, args...)
	if err != nil {
		return nil, fmt.Errorf("load decisions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			eid, locale, at string
			reasons         []byte
			d               Decision
		)
		if err := rows.Scan(&eid, &locale, &d.Unit, &d.Action, &d.DecidedBy, &at, &d.Note, &reasons, &d.ItemPath, &d.ProjectID,
			&d.PairHash, &d.Imported, &d.RecordedBy); err != nil {
			return nil, fmt.Errorf("scan decision: %w", err)
		}
		d.Locale = model.LocaleID(locale)
		if d.DecidedAt, err = time.Parse(decisionTimeLayout, at); err != nil {
			return nil, fmt.Errorf("decision for entry %s: parse decided_at: %w", eid, err)
		}
		if d.Reasons, err = DecodeReasons(reasons); err != nil {
			return nil, err
		}
		out[eid] = append(out[eid], d)
	}
	return out, rows.Err()
}

// attachDecisions fills each entry's history with the decisions that judged
// the pair it holds now.
func (tm *SQLiteStore) attachDecisions(ctx context.Context, entries []Entry) error {
	ids := make([]string, len(entries))
	for i := range entries {
		ids[i] = entries[i].ID
	}
	by, err := tm.loadDecisions(ctx, ids)
	if err != nil {
		return err
	}
	for i := range entries {
		entries[i].Decisions = MatchingDecisions(&entries[i], by[entries[i].ID])
	}
	return nil
}
