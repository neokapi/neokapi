package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/venue"
)

var _ platstore.DecisionIndexReader = (*PostgresStore)(nil)

// The navigation reads of the decision ledger. Each is one query on an index:
// the ledger's key (project, stream, item, unit, variant) for the decisions on
// a block, and idx_unit_decisions_decider for the decisions one person
// recorded. The item is joined by id, so a decision reads under the name its
// item holds now, after a rename as before it.

// decisionIndexColumns is what every navigation read selects, in the order
// scanIndexedDecision reads it.
const decisionIndexColumns = `i.name, d.unit, d.variant, d.status, d.revision, d.basis, d.review_state,
	d.decided_by, d.decided_at, d.note, d.reasons, d.agent_host, d.parked, d.assignee, d.governing_fingerprint, d.updated, d.verdict_at`

const decisionIndexFrom = ` FROM unit_decisions d
	JOIN items i ON i.project_id = d.project_id AND i.stream = d.stream AND i.id = d.item_id`

type rowScanner interface{ Scan(dest ...any) error }

func scanIndexedDecision(r rowScanner, projectID, stream string) (venue.UnitDecision, error) {
	d := venue.UnitDecision{ProjectID: projectID, Stream: stream}
	var verdictAt sql.NullTime
	err := r.Scan(&d.ItemName, &d.Unit, &d.Variant, &d.Status, &d.Revision, &d.Basis,
		&d.ReviewState, &d.DecidedBy, &d.DecidedAt, &d.Note, reasonsInto(&d.Reasons), &d.AgentHost,
		&d.Parked, &d.Assignee, &d.GoverningFingerprint, &d.Updated, &verdictAt)
	d.VerdictAt = verdictAtText(verdictAt)
	return d, err
}

// ListUnitDecisionsOn implements platstore.DecisionIndexReader.
func (s *PostgresStore) ListUnitDecisionsOn(ctx context.Context, projectID, stream, itemName, unit string) ([]venue.UnitDecision, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx, `SELECT `+decisionIndexColumns+decisionIndexFrom+`
		WHERE i.project_id = $1 AND i.stream = $2 AND i.name = $3
		  AND d.project_id = $1 AND d.stream = $2 AND d.unit = $4
		ORDER BY d.variant`,
		projectID, stream, itemName, unit)
	if err != nil {
		return nil, fmt.Errorf("decisions on %s/%s: %w", itemName, unit, err)
	}
	defer rows.Close()
	out := []venue.UnitDecision{}
	for rows.Next() {
		d, err := scanIndexedDecision(rows, projectID, stream)
		if err != nil {
			return nil, fmt.Errorf("scan decision: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListUnitDecisionsOnUnits implements platstore.DecisionIndexReader.
func (s *PostgresStore) ListUnitDecisionsOnUnits(ctx context.Context, projectID, stream string, units []platstore.ItemUnit, limit int) ([]venue.UnitDecision, int, error) {
	stream = storeutil.DefaultStream(stream)
	if len(units) == 0 || limit <= 0 {
		return []venue.UnitDecision{}, 0, nil
	}
	args := []any{projectID, stream}
	pairs := make([]string, 0, len(units))
	for _, u := range units {
		args = append(args, u.ItemName, u.Unit)
		pairs = append(pairs, "($"+strconv.Itoa(len(args)-1)+",$"+strconv.Itoa(len(args))+")")
	}
	where := `
		WHERE i.project_id = $1 AND i.stream = $2 AND d.project_id = $1 AND d.stream = $2
		  AND (i.name, d.unit) IN (` + strings.Join(pairs, ",") + `)`
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*)`+decisionIndexFrom+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count decisions on units: %w", err)
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `SELECT `+decisionIndexColumns+decisionIndexFrom+where+`
		ORDER BY d.decided_at DESC, i.name, d.unit, d.variant
		LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, 0, fmt.Errorf("decisions on units: %w", err)
	}
	defer rows.Close()
	out := []venue.UnitDecision{}
	for rows.Next() {
		d, err := scanIndexedDecision(rows, projectID, stream)
		if err != nil {
			return nil, 0, fmt.Errorf("scan decision: %w", err)
		}
		out = append(out, d)
	}
	return out, total, rows.Err()
}

// UnitDecisionsOf implements platstore.DecisionIndexReader. The units travel as
// two arrays, so a push that names thousands is one query, and each is looked
// up by the ledger's key.
func (s *PostgresStore) UnitDecisionsOf(ctx context.Context, projectID, stream string, units []platstore.ItemUnit) ([]venue.UnitDecision, error) {
	return unitDecisionsOn(ctx, s.db, projectID, stream, units)
}

// unitDecisionsOn is UnitDecisionsOf on q, which is the pool or one
// transaction.
func unitDecisionsOn(ctx context.Context, q Runner, projectID, stream string, units []platstore.ItemUnit) ([]venue.UnitDecision, error) {
	if len(units) == 0 {
		return nil, nil
	}
	stream = storeutil.DefaultStream(stream)
	items, names := make([]string, len(units)), make([]string, len(units))
	for i, u := range units {
		items[i], names[i] = u.ItemName, u.Unit
	}
	rows, err := q.QueryContext(ctx,
		`WITH u AS MATERIALIZED (SELECT DISTINCT item, unit FROM unnest($3::text[], $4::text[]) AS u(item, unit))
		SELECT `+decisionIndexColumns+` FROM u
		JOIN items i ON i.project_id = $1 AND i.stream = $2 AND i.name = u.item
		JOIN unit_decisions d ON d.project_id = $1 AND d.stream = $2 AND d.item_id = i.id AND d.unit = u.unit`,
		projectID, stream, items, names)
	if err != nil {
		return nil, fmt.Errorf("decisions of the named units: %w", err)
	}
	defer rows.Close()
	var out []venue.UnitDecision
	for rows.Next() {
		d, err := scanIndexedDecision(rows, projectID, stream)
		if err != nil {
			return nil, fmt.Errorf("scan decision: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListUnitDecisionsBy implements platstore.DecisionIndexReader.
func (s *PostgresStore) ListUnitDecisionsBy(ctx context.Context, projectID, stream, decidedBy string, limit int) ([]venue.UnitDecision, int, error) {
	stream = storeutil.DefaultStream(stream)
	if limit <= 0 {
		return []venue.UnitDecision{}, 0, nil
	}
	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*)`+decisionIndexFrom+` WHERE d.project_id = $1 AND d.stream = $2 AND d.decided_by = $3`,
		projectID, stream, decidedBy).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count decisions by %q: %w", decidedBy, err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+decisionIndexColumns+decisionIndexFrom+`
		WHERE d.project_id = $1 AND d.stream = $2 AND d.decided_by = $3
		ORDER BY d.decided_at DESC, d.item_id, d.unit, d.variant
		LIMIT $4`,
		projectID, stream, decidedBy, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("decisions by %q: %w", decidedBy, err)
	}
	defer rows.Close()
	out := []venue.UnitDecision{}
	for rows.Next() {
		d, err := scanIndexedDecision(rows, projectID, stream)
		if err != nil {
			return nil, 0, fmt.Errorf("scan decision: %w", err)
		}
		out = append(out, d)
	}
	return out, total, rows.Err()
}
