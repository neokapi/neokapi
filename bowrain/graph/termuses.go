package graph

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/contextnav"
)

var _ contextnav.TermUseIndex = (*SQLGraphStore)(nil)

// TermUseTallies implements contextnav.TermUseIndex: one grouped read of the
// project's uses_term edges, found through the property index by the scope
// every edge carries (contextgraph.Scope.Properties). Each concept answers
// with the blocks that use it, its occurrences and the blocks that reach for
// a discouraged spelling. documents, when non-nil, keeps the uses in those
// files.
func (s *SQLGraphStore) TermUseTallies(ctx context.Context, scope contextgraph.Scope, documents []string) ([]contextnav.TermUseTally, error) {
	if documents != nil && len(documents) == 0 {
		return []contextnav.TermUseTally{}, nil
	}
	args := []any{contextgraph.EdgeUsesTerm, sqlPropsJSON(scope.Properties())}
	where := `label = $1 AND properties @> $2`
	if documents != nil {
		args = append(args, documents)
		where += ` AND properties->>'document' = ANY($3)`
	}
	rows, err := s.pool.Query(ctx, `
SELECT target,
       COUNT(DISTINCT source),
       COALESCE(SUM(COALESCE(NULLIF(properties->>'count', ''), '1')::int), 0),
       COUNT(DISTINCT source) FILTER (WHERE properties->>'term_status' IN ('forbidden', 'deprecated')),
       COALESCE(MIN(properties->>'term') FILTER (WHERE COALESCE(properties->>'term_status', '') NOT IN ('forbidden', 'deprecated')),
                MIN(properties->>'term'), '')
  FROM graph_edges
 WHERE `+where+`
 GROUP BY target`, args...)
	if err != nil {
		return nil, fmt.Errorf("tally term uses: %w", err)
	}
	defer rows.Close()
	out := []contextnav.TermUseTally{}
	for rows.Next() {
		var target string
		var t contextnav.TermUseTally
		if err := rows.Scan(&target, &t.Blocks, &t.Uses, &t.Breaks, &t.Term); err != nil {
			return nil, fmt.Errorf("scan term use tally: %w", err)
		}
		id, ok := contextgraph.ParseNodeID(target)
		if !ok || id.Label != contextgraph.NodeConcept {
			continue
		}
		t.ConceptID = id.Local
		out = append(out, t)
	}
	return out, rows.Err()
}
