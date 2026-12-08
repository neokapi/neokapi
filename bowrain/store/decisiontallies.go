package store

import (
	"context"
	"fmt"
	"strconv"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

var _ platstore.DecisionTallier = (*PostgresStore)(nil)

// The lenses' reads of the decision ledger. Each is one grouped query over the
// stream's decisions, found through idx_unit_decisions_project and joined to
// the items by id, so a decision counts under the name its item holds now.

// TallyDecisions implements platstore.DecisionTallier.
func (s *PostgresStore) TallyDecisions(ctx context.Context, q platstore.DecisionTallyQuery) ([]platstore.DecisionTallyRow, error) {
	stream := storeutil.DefaultStream(q.Stream)
	if q.Items != nil && len(q.Items) == 0 {
		return []platstore.DecisionTallyRow{}, nil
	}
	group := "d.decided_by"
	if q.ByDay {
		group = "substr(d.decided_at, 1, 10)"
	}
	args := []any{q.ProjectID, stream}
	where := `d.project_id = $1 AND d.stream = $2 AND i.project_id = $1 AND i.stream = $2`
	if q.Items != nil {
		args = append(args, q.Items)
		where += ` AND i.name = ANY($` + strconv.Itoa(len(args)) + `)`
	}
	if !q.Since.IsZero() {
		args = append(args, q.Since.UTC().Format(time.RFC3339))
		where += ` AND d.decided_at >= $` + strconv.Itoa(len(args))
	}
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(`+group+`, ''), i.name, COUNT(*)`+decisionIndexFrom+`
		WHERE `+where+`
		GROUP BY 1, 2`, args...)
	if err != nil {
		return nil, fmt.Errorf("tally decisions: %w", err)
	}
	defer rows.Close()
	out := []platstore.DecisionTallyRow{}
	for rows.Next() {
		var r platstore.DecisionTallyRow
		var key string
		if err := rows.Scan(&key, &r.ItemName, &r.Decisions); err != nil {
			return nil, fmt.Errorf("scan decision tally: %w", err)
		}
		if q.ByDay {
			r.Day = key
		} else {
			r.DecidedBy = key
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// TallyReviewsWaiting implements platstore.DecisionTallier: the decisions
// assigned to a member for review that no review has settled, per assignee.
func (s *PostgresStore) TallyReviewsWaiting(ctx context.Context, projectID, stream string, items []string) (map[string]int, error) {
	stream = storeutil.DefaultStream(stream)
	if items != nil && len(items) == 0 {
		return map[string]int{}, nil
	}
	args := []any{projectID, stream}
	where := `d.project_id = $1 AND d.stream = $2 AND i.project_id = $1 AND i.stream = $2
		  AND d.assignee <> '' AND d.review_state NOT IN ('approved', 'rejected')`
	if items != nil {
		args = append(args, items)
		where += ` AND i.name = ANY($3)`
	}
	rows, err := s.db.QueryContext(ctx, `SELECT d.assignee, COUNT(*)`+decisionIndexFrom+`
		WHERE `+where+`
		GROUP BY d.assignee`, args...)
	if err != nil {
		return nil, fmt.Errorf("tally waiting reviews: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var who string
		var n int
		if err := rows.Scan(&who, &n); err != nil {
			return nil, fmt.Errorf("scan waiting reviews: %w", err)
		}
		out[who] = n
	}
	return out, rows.Err()
}
