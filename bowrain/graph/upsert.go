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
// and again, and an insert that conflicts is the normal case. It clears what it
// is about to write, so a row that no longer projects is removed. The SQLite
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

// upsertNodes writes nodes on tx, upsertChunk rows per batch.
func upsertNodes(ctx context.Context, tx pgx.Tx, nodes []*coreg.Node, now time.Time) error {
	for chunk := range slices.Chunk(nodes, upsertChunk) {
		batch := &pgx.Batch{}
		for _, node := range chunk {
			if node.CreatedAt.IsZero() {
				node.CreatedAt = now
			}
			node.UpdatedAt = now
			batch.Queue(
				`INSERT INTO graph_nodes (id, label, properties, created_at, updated_at)
				 VALUES ($1, $2, $3, $4, $5)
				 ON CONFLICT (id) DO UPDATE SET
				   label = EXCLUDED.label,
				   properties = EXCLUDED.properties,
				   updated_at = EXCLUDED.updated_at`,
				node.ID, node.Label, sqlPropsJSON(node.Properties), node.CreatedAt, node.UpdatedAt)
		}
		br := tx.SendBatch(ctx, batch)
		for _, node := range chunk {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return fmt.Errorf("upsert node %s: %w", node.ID, err)
			}
		}
		if err := br.Close(); err != nil {
			return fmt.Errorf("close node batch: %w", err)
		}
	}
	return nil
}

// upsertEdges writes edges on tx, upsertChunk rows per batch.
func upsertEdges(ctx context.Context, tx pgx.Tx, edges []*coreg.Edge, now time.Time) error {
	for chunk := range slices.Chunk(edges, upsertChunk) {
		batch := &pgx.Batch{}
		for _, edge := range chunk {
			if edge.CreatedAt.IsZero() {
				edge.CreatedAt = now
			}
			edge.UpdatedAt = now
			validity, verr := sqlValidityJSON(edge.Validity)
			if verr != nil {
				return fmt.Errorf("marshal validity for edge %s: %w", edge.ID, verr)
			}
			batch.Queue(
				`INSERT INTO graph_edges (id, source, target, label, properties, validity, created_at, updated_at)
				 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
				 ON CONFLICT (id) DO UPDATE SET
				   source = EXCLUDED.source,
				   target = EXCLUDED.target,
				   label = EXCLUDED.label,
				   properties = EXCLUDED.properties,
				   validity = EXCLUDED.validity,
				   updated_at = EXCLUDED.updated_at`,
				edge.ID, edge.Source, edge.Target, edge.Label,
				sqlPropsJSON(edge.Properties), validity, edge.CreatedAt, edge.UpdatedAt)
		}
		br := tx.SendBatch(ctx, batch)
		for _, edge := range chunk {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return fmt.Errorf("upsert edge %s: %w", edge.ID, err)
			}
		}
		if err := br.Close(); err != nil {
			return fmt.Errorf("close edge batch: %w", err)
		}
	}
	return nil
}

// ScopeWriter writes nodes and edges into a scope that ReplaceInScope has
// cleared, on the replacement's transaction.
type ScopeWriter struct {
	tx  pgx.Tx
	now time.Time
}

// UpsertNodes writes nodes as part of the replacement.
func (w *ScopeWriter) UpsertNodes(ctx context.Context, nodes []*coreg.Node) error {
	return upsertNodes(ctx, w.tx, nodes, w.now)
}

// UpsertEdges writes edges as part of the replacement. The nodes an edge joins
// must already be written, by this replacement or before it.
func (w *ScopeWriter) UpsertEdges(ctx context.Context, edges []*coreg.Edge) error {
	return upsertEdges(ctx, w.tx, edges, w.now)
}

// ReplaceInScope clears the given edge and node labels within scope and runs
// write to put the scope's new rows in their place, all on one transaction.
// Readers see the old rows until it commits, and a write that fails leaves
// them in place. The writer may stream its rows in parts, so a caller never
// holds the whole replacement in memory.
func (s *SQLGraphStore) ReplaceInScope(ctx context.Context, scope map[string]string, edgeLabels, nodeLabels []string, write func(*ScopeWriter) error) error {
	if len(scope) == 0 {
		return errors.New("graph: replace: refusing an unscoped replacement over a shared graph")
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := deleteByLabelInScope(ctx, tx, "graph_edges", scope, edgeLabels); err != nil {
			return err
		}
		if _, err := deleteByLabelInScope(ctx, tx, "graph_nodes", scope, nodeLabels); err != nil {
			return err
		}
		return write(&ScopeWriter{tx: tx, now: time.Now().UTC()})
	})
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
