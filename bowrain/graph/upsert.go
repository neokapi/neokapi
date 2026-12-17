package graph

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	coreg "github.com/neokapi/neokapi/core/graph"
)

// Upserts and scoped deletes: the writes a projection needs.
//
// A context-graph writer rebuilds a subgraph, so it writes the same ids again
// and again, and an insert that conflicts is the normal case. A row that no
// longer projects is removed once the rebuild has written the rest. The SQLite
// reference (host/storage/graph/upsert.go) carries the same operations, and the
// two dialects must agree.
//
// This store spans every workspace, project and stream, so a delete here names
// the scope properties it may remove. The local store holds one project and
// clears a label outright.

// UpsertNode writes a node, replacing any node already under its id.
func (s *SQLGraphStore) UpsertNode(ctx context.Context, node *coreg.Node) error {
	return s.BulkUpsertNodes(ctx, []*coreg.Node{node})
}

// UpsertEdge writes an edge, replacing any edge already under its id.
func (s *SQLGraphStore) UpsertEdge(ctx context.Context, edge *coreg.Edge) error {
	return s.BulkUpsertEdges(ctx, []*coreg.Edge{edge})
}

// upsertChunk bounds how many rows one pgx batch carries. A batch is encoded
// into a single buffer before it is sent, so an unbounded one holds a second
// copy of everything being written.
const upsertChunk = 500

// BulkUpsertNodes writes every node in one transaction. created_at is preserved
// on a row that already exists: a node re-projected from unchanged sources is
// the same node, and moving its creation instant forward would erase when the
// graph first knew about it.
func (s *SQLGraphStore) BulkUpsertNodes(ctx context.Context, nodes []*coreg.Node) error {
	if len(nodes) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		return upsertNodes(ctx, tx, nodes, time.Now().UTC())
	})
}

// BulkUpsertEdges writes every edge in one transaction.
func (s *SQLGraphStore) BulkUpsertEdges(ctx context.Context, edges []*coreg.Edge) error {
	if len(edges) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		return upsertEdges(ctx, tx, edges, time.Now().UTC())
	})
}

func (s *SQLGraphStore) inTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// The upserts write a row only when it differs from the stored one. A rebuild
// re-projects mostly unchanged state, and an unchanged row then costs a read:
// no new tuple, no index or GIN maintenance, and no row lock. updated_at is
// therefore when the row last changed, and created_at when it was first
// written.
//
// Each chunk is one statement over arrays rather than one per row. The UPDATE
// changes the rows that exist and differ; the INSERT adds those that do not
// exist. Both read the same snapshot, so a row the UPDATE touched is not
// inserted again; the conflict clause covers a row another transaction
// inserted after the snapshot was taken.

const upsertNodesSQL = `
WITH v AS (
	SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::timestamptz[])
		AS v(id, label, properties, created_at)
), changed AS (
	UPDATE graph_nodes n
	SET label = v.label, properties = v.properties::jsonb, updated_at = $5
	FROM v
	WHERE n.id = v.id
	  AND (n.label, n.properties) IS DISTINCT FROM (v.label, v.properties::jsonb)
)
INSERT INTO graph_nodes (id, label, properties, created_at, updated_at)
SELECT v.id, v.label, v.properties::jsonb, v.created_at, $5
FROM v
WHERE NOT EXISTS (SELECT 1 FROM graph_nodes n WHERE n.id = v.id)
ON CONFLICT (id) DO UPDATE
SET label = EXCLUDED.label, properties = EXCLUDED.properties, updated_at = EXCLUDED.updated_at
WHERE (graph_nodes.label, graph_nodes.properties) IS DISTINCT FROM (EXCLUDED.label, EXCLUDED.properties)`

const upsertEdgesSQL = `
WITH v AS (
	SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::timestamptz[])
		AS v(id, source, target, label, properties, validity, created_at)
), changed AS (
	UPDATE graph_edges e
	SET source = v.source, target = v.target, label = v.label,
	    properties = v.properties::jsonb, validity = v.validity::jsonb, updated_at = $8
	FROM v
	WHERE e.id = v.id
	  AND (e.source, e.target, e.label, e.properties, e.validity)
	      IS DISTINCT FROM (v.source, v.target, v.label, v.properties::jsonb, v.validity::jsonb)
)
INSERT INTO graph_edges (id, source, target, label, properties, validity, created_at, updated_at)
SELECT v.id, v.source, v.target, v.label, v.properties::jsonb, v.validity::jsonb, v.created_at, $8
FROM v
WHERE NOT EXISTS (SELECT 1 FROM graph_edges e WHERE e.id = v.id)
ON CONFLICT (id) DO UPDATE
SET source = EXCLUDED.source, target = EXCLUDED.target, label = EXCLUDED.label,
    properties = EXCLUDED.properties, validity = EXCLUDED.validity, updated_at = EXCLUDED.updated_at
WHERE (graph_edges.source, graph_edges.target, graph_edges.label, graph_edges.properties, graph_edges.validity)
      IS DISTINCT FROM (EXCLUDED.source, EXCLUDED.target, EXCLUDED.label, EXCLUDED.properties, EXCLUDED.validity)`

// lastByID keeps the last of each id's entries in rows, in first-seen order.
// One statement cannot update a row twice, and when a chunk names an id twice
// the later entry is the one a row-at-a-time write would have left.
func lastByID[T any](rows []T, id func(T) string) []T {
	at := make(map[string]int, len(rows))
	out := make([]T, 0, len(rows))
	for _, r := range rows {
		if i, ok := at[id(r)]; ok {
			out[i] = r
			continue
		}
		at[id(r)] = len(out)
		out = append(out, r)
	}
	return out
}

// upsertNodes writes nodes on tx, upsertChunk rows per statement.
func upsertNodes(ctx context.Context, tx pgx.Tx, nodes []*coreg.Node, now time.Time) error {
	for chunk := range slices.Chunk(nodes, upsertChunk) {
		chunk = lastByID(chunk, func(n *coreg.Node) string { return n.ID })
		ids := make([]string, len(chunk))
		labels := make([]string, len(chunk))
		props := make([]string, len(chunk))
		created := make([]time.Time, len(chunk))
		for i, node := range chunk {
			if node.CreatedAt.IsZero() {
				node.CreatedAt = now
			}
			node.UpdatedAt = now
			ids[i], labels[i], props[i], created[i] = node.ID, node.Label, string(sqlPropsJSON(node.Properties)), node.CreatedAt
		}
		if _, err := tx.Exec(ctx, upsertNodesSQL, ids, labels, props, created, now); err != nil {
			return fmt.Errorf("upsert %d nodes from %s: %w", len(chunk), chunk[0].ID, err)
		}
	}
	return nil
}

// upsertEdges writes edges on tx, upsertChunk rows per statement.
func upsertEdges(ctx context.Context, tx pgx.Tx, edges []*coreg.Edge, now time.Time) error {
	for chunk := range slices.Chunk(edges, upsertChunk) {
		chunk = lastByID(chunk, func(e *coreg.Edge) string { return e.ID })
		ids := make([]string, len(chunk))
		sources := make([]string, len(chunk))
		targets := make([]string, len(chunk))
		labels := make([]string, len(chunk))
		props := make([]string, len(chunk))
		validity := make([]*string, len(chunk))
		created := make([]time.Time, len(chunk))
		for i, edge := range chunk {
			if edge.CreatedAt.IsZero() {
				edge.CreatedAt = now
			}
			edge.UpdatedAt = now
			v, verr := sqlValidityJSON(edge.Validity)
			if verr != nil {
				return fmt.Errorf("marshal validity for edge %s: %w", edge.ID, verr)
			}
			if v != nil {
				js := string(v)
				validity[i] = &js
			}
			ids[i], sources[i], targets[i], labels[i] = edge.ID, edge.Source, edge.Target, edge.Label
			props[i], created[i] = string(sqlPropsJSON(edge.Properties)), edge.CreatedAt
		}
		if _, err := tx.Exec(ctx, upsertEdgesSQL, ids, sources, targets, labels, props, validity, created, now); err != nil {
			return fmt.Errorf("upsert %d edges from %s: %w", len(chunk), chunk[0].ID, err)
		}
	}
	return nil
}

// ScopeWriter writes nodes and edges into a scope that ReplaceInScope is
// replacing, on the replacement's transaction. It records the ids it wrote, so
// the replacement can remove what this pass did not write.
type ScopeWriter struct {
	tx    pgx.Tx
	now   time.Time
	nodes map[string]struct{}
	edges map[string]struct{}
}

// UpsertNodes writes nodes as part of the replacement.
func (w *ScopeWriter) UpsertNodes(ctx context.Context, nodes []*coreg.Node) error {
	for _, n := range nodes {
		w.nodes[n.ID] = struct{}{}
	}
	return upsertNodes(ctx, w.tx, nodes, w.now)
}

// UpsertEdges writes edges as part of the replacement. The nodes an edge joins
// must already be written, by this replacement or before it.
func (w *ScopeWriter) UpsertEdges(ctx context.Context, edges []*coreg.Edge) error {
	for _, e := range edges {
		w.edges[e.ID] = struct{}{}
	}
	return upsertEdges(ctx, w.tx, edges, w.now)
}

// ReplaceInScope replaces the rows with the given edge and node labels within
// scope by what write writes, all on one transaction. Readers see the old rows
// until it commits, and a write that fails leaves them in place. The writer
// may stream its rows in parts, so a caller never holds the whole replacement
// in memory.
//
// The replacement is a diff, not a clear and a rewrite. write upserts every
// row of the new projection, which changes only the rows that differ, and the
// rows of those labels in scope that the pass did not write are deleted
// afterwards. The result is the one a clear and a rewrite leaves, and a pass
// over unchanged state writes nothing: no deletes, no cascade checks, no index
// maintenance, and no row held locked for the length of the pass.
//
// Replacements of one scope run one at a time: the second waits for the first
// to commit and then finds little to change.
func (s *SQLGraphStore) ReplaceInScope(ctx context.Context, scope map[string]string, edgeLabels, nodeLabels []string, write func(*ScopeWriter) error) error {
	if len(scope) == 0 {
		return errors.New("graph: replace: refusing an unscoped replacement over a shared graph")
	}
	scopeJSON := sqlPropsJSON(scope)
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`SELECT pg_advisory_xact_lock(hashtextextended('graph_scope:' || $1, 0))`, string(scopeJSON)); err != nil {
			return fmt.Errorf("graph: replace: lock the scope: %w", err)
		}
		w := &ScopeWriter{tx: tx, now: time.Now().UTC(), nodes: map[string]struct{}{}, edges: map[string]struct{}{}}
		if err := write(w); err != nil {
			return err
		}
		// Edges first: a stale node's delete then finds fewer edges to
		// cascade to.
		if err := deleteUnwritten(ctx, tx, "graph_edges", scopeJSON, edgeLabels, w.edges); err != nil {
			return err
		}
		return deleteUnwritten(ctx, tx, "graph_nodes", scopeJSON, nodeLabels, w.nodes)
	})
}

// deleteChunk bounds how many ids one stale-row delete names.
const deleteChunk = 1000

// deleteUnwritten deletes the rows of table with one of labels whose
// properties contain scope and whose id is not in written.
func deleteUnwritten(ctx context.Context, tx pgx.Tx, table string, scopeJSON []byte, labels []string, written map[string]struct{}) error {
	if len(labels) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx,
		`SELECT id FROM `+table+` WHERE label = ANY($1) AND properties @> $2`, labels, scopeJSON)
	if err != nil {
		return fmt.Errorf("graph: replace: list %s in scope: %w", table, err)
	}
	var stale []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("graph: replace: list %s in scope: %w", table, err)
		}
		if _, ok := written[id]; !ok {
			stale = append(stale, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("graph: replace: list %s in scope: %w", table, err)
	}
	for chunk := range slices.Chunk(stale, deleteChunk) {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE id = ANY($1)`, chunk); err != nil {
			return fmt.Errorf("graph: replace: delete stale %s: %w", table, err)
		}
	}
	return nil
}

// DeleteEdgesByLabelInScope removes every edge with one of the given labels
// whose properties contain the scope. An empty scope is refused rather than
// treated as "everything": a writer that forgot its scope would otherwise erase
// the whole workspace's edges, and the failure would look like an empty graph.
func (s *SQLGraphStore) DeleteEdgesByLabelInScope(ctx context.Context, scope map[string]string, labels ...string) (int64, error) {
	return deleteByLabelInScope(ctx, s.pool, "graph_edges", scope, labels)
}

// DeleteNodesByLabelInScope removes every node with one of the given labels
// whose properties contain the scope. Incident edges cascade.
func (s *SQLGraphStore) DeleteNodesByLabelInScope(ctx context.Context, scope map[string]string, labels ...string) (int64, error) {
	return deleteByLabelInScope(ctx, s.pool, "graph_nodes", scope, labels)
}

// execer is what a scoped delete runs on: the pool, or a replacement's
// transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func deleteByLabelInScope(ctx context.Context, db execer, table string, scope map[string]string, labels []string) (int64, error) {
	if len(labels) == 0 {
		return 0, nil
	}
	if len(scope) == 0 {
		return 0, fmt.Errorf("graph: delete from %s: refusing an unscoped delete over a shared graph", table)
	}
	tag, err := db.Exec(ctx,
		`DELETE FROM `+table+` WHERE label = ANY($1) AND properties @> $2`,
		labels, sqlPropsJSON(scope))
	if err != nil {
		return 0, fmt.Errorf("delete from %s by label in scope: %w", table, err)
	}
	return tag.RowsAffected(), nil
}
