package graph

import (
	"context"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/contextnav"
)

// TermUseTallies implements contextnav.TermUseIndex: one grouped read of the
// project's uses_term edges. The project's blocks share one id prefix, so the
// read is a range on the source index, and each concept answers with the
// blocks that use it, its occurrences and the blocks that reach for a
// discouraged spelling. documents, when non-nil, keeps the uses in those
// files.
func (s *SQLiteGraphStore) TermUseTallies(ctx context.Context, scope contextgraph.Scope, documents []string) ([]contextnav.TermUseTally, error) {
	if documents != nil && len(documents) == 0 {
		return []contextnav.TermUseTally{}, nil
	}
	lo := contextgraph.NodeID{Label: contextgraph.NodeBlock, Scope: scope}.String()
	// The ids of the scope's blocks sort between the prefix and the prefix
	// with its last byte, the colon, raised by one.
	hi := lo[:len(lo)-1] + ";"
	args := []any{lo, hi, contextgraph.EdgeUsesTerm}
	where := `source >= ? AND source < ? AND label = ?`
	if documents != nil {
		marks := make([]string, len(documents))
		for i, d := range documents {
			marks[i] = "?"
			args = append(args, d)
		}
		where += ` AND json_extract(properties, '$.document') IN (` + strings.Join(marks, ",") + `)`
	}
	// INDEXED BY keeps the planner on the source index: without statistics it
	// prefers the label index, which holds every uses_term edge of every
	// project the store holds.
	rows, err := s.db.QueryContext(ctx, `
SELECT target,
       COUNT(DISTINCT source),
       SUM(CAST(COALESCE(json_extract(properties, '$.count'), '1') AS INTEGER)),
       COUNT(DISTINCT CASE WHEN json_extract(properties, '$.term_status') IN ('forbidden', 'deprecated') THEN source END),
       COALESCE(MIN(CASE WHEN COALESCE(json_extract(properties, '$.term_status'), '') NOT IN ('forbidden', 'deprecated')
                         THEN json_extract(properties, '$.term') END),
                MIN(json_extract(properties, '$.term')), '')
  FROM graph_edges INDEXED BY idx_graph_edges_source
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
