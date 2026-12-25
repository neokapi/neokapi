package graph

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/core/contextgraph"
)

// ReachedItem is one item of a project's stream that a context change
// reaches: an item whose blocks the change applies to.
type ReachedItem struct {
	ProjectID string
	Stream    string
	Item      string
}

// ConceptUses returns the texts of a project's stream that use one of the
// concepts, by content key, with the languages whose translation uses it. "" is
// the source text, whose use every translation answers for. Blocks of one text
// share a key.
func (s *SQLGraphStore) ConceptUses(ctx context.Context, workspaceID, projectID, stream string, conceptIDs []string) (map[string][]string, error) {
	scope := contextgraph.Scope{Workspace: workspaceID, Project: projectID, Stream: stream}
	targets := make([]string, 0, len(conceptIDs))
	for _, id := range conceptIDs {
		targets = append(targets, contextgraph.ConceptNodeID(scope, id))
	}
	rows, err := s.pool.Query(ctx, `
SELECT source, array_agg(DISTINCT COALESCE(properties->>'locale', ''))
  FROM graph_edges
 WHERE label = $1 AND properties @> $2 AND target = ANY($3)
 GROUP BY 1`, contextgraph.EdgeUsesTerm, sqlPropsJSON(scope.Properties()), targets)
	if err != nil {
		return nil, fmt.Errorf("concept uses: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var source string
		var locales []string
		if err := rows.Scan(&source, &locales); err != nil {
			return nil, fmt.Errorf("concept uses: %w", err)
		}
		if n, ok := contextgraph.ParseNodeID(source); ok {
			out[n.Local] = locales
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("concept uses: %w", err)
	}
	return out, nil
}

// ConceptReach returns the items of the workspace whose blocks use one of the
// concepts, through the uses_term edges, each item once and in a stable
// order. A use in a block's source and a use in one of its translations both
// reach the item. No concept ids reaches every item that uses any concept of
// the workspace: a change whose concepts are not named, such as a change-set
// merge or a push of terms. At most limit items are returned, and more
// reports that the reach holds more.
//
// The edges are those the graph holds now, so a caller asks after the
// graph is rebuilt against the changed terms (termsGraphRefresher).
func (s *SQLGraphStore) ConceptReach(ctx context.Context, workspaceID string, conceptIDs []string, limit int) (items []ReachedItem, more bool, err error) {
	if workspaceID == "" {
		return nil, false, nil
	}
	scope := contextgraph.Scope{Workspace: workspaceID}
	args := []any{contextgraph.EdgeUsesTerm, sqlPropsJSON(scope.Properties()), limit + 1}
	where := `label = $1 AND properties @> $2`
	if len(conceptIDs) > 0 {
		targets := make([]string, 0, len(conceptIDs))
		for _, id := range conceptIDs {
			targets = append(targets, contextgraph.ConceptNodeID(scope, id))
		}
		args = append(args, targets)
		where += ` AND target = ANY($4)`
	}
	rows, err := s.pool.Query(ctx, `
SELECT DISTINCT properties->>'project', COALESCE(properties->>'stream', ''), properties->>'document'
  FROM graph_edges
 WHERE `+where+`
   AND COALESCE(properties->>'project', '') <> ''
   AND COALESCE(properties->>'document', '') <> ''
 ORDER BY 1, 2, 3
 LIMIT $3`, args...)
	if err != nil {
		return nil, false, fmt.Errorf("concept reach: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var it ReachedItem
		if err := rows.Scan(&it.ProjectID, &it.Stream, &it.Item); err != nil {
			return nil, false, fmt.Errorf("concept reach: %w", err)
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("concept reach: %w", err)
	}
	if len(items) > limit {
		return items[:limit], true, nil
	}
	return items, false, nil
}
