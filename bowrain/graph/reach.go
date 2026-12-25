package graph

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/core/contextgraph"
)

// ReachedStream is a stream of a project in which a context change applies to
// texts, and how many.
type ReachedStream struct {
	ProjectID string
	Stream    string
	Texts     int
}

// ConceptUses returns the texts of a project's stream that use one of the
// concepts, by content key, with the languages whose translation uses it. "" is
// the source text, whose use every translation answers for. Blocks of one text
// share a key, whichever documents hold them. No concept ids returns the texts
// that use any.
func (s *SQLGraphStore) ConceptUses(ctx context.Context, workspaceID, projectID, stream string, conceptIDs []string) (map[string][]string, error) {
	where, args := usesOf(contextgraph.Scope{Workspace: workspaceID, Project: projectID, Stream: stream}, conceptIDs)
	rows, err := s.pool.Query(ctx, `
SELECT source, array_agg(DISTINCT COALESCE(properties->>'locale', ''))
  FROM graph_edges WHERE `+where+`
 GROUP BY 1`, args...)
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

// ConceptReach returns the streams of the workspace that hold texts using one of
// the concepts, through the uses_term edges, in a stable order. A use in a block's
// source and a use in one of its translations both count. No concept ids asks for
// the texts that use any concept of the workspace: a change whose concepts are not
// named, such as a push of terms. ConceptUses names the texts of a stream.
//
// The edges are those the graph holds now, so a caller asks after the
// graph is rebuilt against the changed terms (termsGraphRefresher).
func (s *SQLGraphStore) ConceptReach(ctx context.Context, workspaceID string, conceptIDs []string) ([]ReachedStream, error) {
	if workspaceID == "" {
		return nil, nil
	}
	where, args := usesOf(contextgraph.Scope{Workspace: workspaceID}, conceptIDs)
	rows, err := s.pool.Query(ctx, `
SELECT properties->>'project', COALESCE(properties->>'stream', ''), count(DISTINCT source)
  FROM graph_edges WHERE `+where+` AND COALESCE(properties->>'project', '') <> ''
 GROUP BY 1, 2 ORDER BY 1, 2`, args...)
	if err != nil {
		return nil, fmt.Errorf("concept reach: %w", err)
	}
	defer rows.Close()
	var out []ReachedStream
	for rows.Next() {
		var r ReachedStream
		if err := rows.Scan(&r.ProjectID, &r.Stream, &r.Texts); err != nil {
			return nil, fmt.Errorf("concept reach: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("concept reach: %w", err)
	}
	return out, nil
}

// usesOf is the condition on graph_edges for the uses, in scope, of one of the
// concepts, or of any when none is named.
func usesOf(scope contextgraph.Scope, conceptIDs []string) (where string, args []any) {
	where, args = `label = $1 AND properties @> $2`, []any{contextgraph.EdgeUsesTerm, sqlPropsJSON(scope.Properties())}
	if len(conceptIDs) == 0 {
		return where, args
	}
	targets := make([]string, 0, len(conceptIDs))
	for _, id := range conceptIDs {
		targets = append(targets, contextgraph.ConceptNodeID(scope, id))
	}
	return where + ` AND target = ANY($3)`, append(args, targets)
}
