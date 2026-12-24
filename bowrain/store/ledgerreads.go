package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// LedgerReads is the reads a write makes to record itself on a project's
// context ledger: the projects, a project's context key, and its ledger
// objects. Bound to a transaction, they run on that transaction's connection,
// so a write that holds a row lock never waits on the pool for a second one:
// with every pooled connection held by a transaction waiting on that lock,
// the second would never come.
type LedgerReads struct{ q Runner }

// LedgerReadsOn is the ledger reads run on q, a transaction or the pool.
func (s *PostgresStore) LedgerReadsOn(q storage.Runner) LedgerReads { return LedgerReads{q: q} }

// LedgerReadsAt is the ledger reads run on q, for a caller that holds the
// transaction and not the store.
func LedgerReadsAt(q storage.Runner) LedgerReads { return LedgerReads{q: q} }

// ListWorkspaceProjects returns the workspace's projects that are not
// archived, by name.
func (r LedgerReads) ListWorkspaceProjects(ctx context.Context, workspaceID string) ([]*platstore.Project, error) {
	return listWorkspaceProjects(ctx, r.q, workspaceID)
}

// ContextKey returns the project key the project's context is bound to.
func (r LedgerReads) ContextKey(ctx context.Context, projectID string) (string, error) {
	return contextKeyTx(ctx, r.q, projectID)
}

// ListContextObjects returns the names of the project's objects under dir.
func (r LedgerReads) ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error) {
	return listContextObjects(ctx, r.q, projectID, dir)
}

// ContextObjectVersions returns the versions of the project's objects under
// dir, by name.
func (r LedgerReads) ContextObjectVersions(ctx context.Context, projectID, dir string) (map[string]platstore.ObjectVersion, error) {
	return contextObjectVersions(ctx, r.q, projectID, dir)
}

// GetContextObject returns one of the project's objects.
func (r LedgerReads) GetContextObject(ctx context.Context, projectID, name string) (*platstore.ContextObject, error) {
	return getContextObject(ctx, r.q, projectID, name)
}

// StreamContextObjects reads several of the project's objects in one query
// (platstore.ContextObjectStreamer).
func (r LedgerReads) StreamContextObjects(ctx context.Context, projectID string, names []string, fn func(*platstore.ContextObject) error) error {
	return streamContextObjects(ctx, r.q, projectID, names, fn)
}

// JudgedDir holds the server's judgements of a project's operations, beside
// the context layout (storeutil.JudgedDir).
const JudgedDir = storeutil.JudgedDir

// JudgementObjectName is the object one judgement is kept in.
func JudgementObjectName(id string) string { return storeutil.JudgementObjectName(id) }

// ProjectWorkspace returns the id of the workspace a project is filed under,
// empty for a project it does not hold.
func (r LedgerReads) ProjectWorkspace(ctx context.Context, projectID string) (string, error) {
	var ws string
	err := r.q.QueryRowContext(ctx, `SELECT workspace_id FROM projects WHERE id = $1`, projectID).Scan(&ws)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the workspace of project %s: %w", projectID, err)
	}
	return ws, nil
}

// LedgerReads is the ledger reads run on the push's own transaction.
func (a pushApply) LedgerReads() LedgerReads { return LedgerReads{q: a.tx} }

// ContextProject is a project and the key its context is bound to, empty when
// no push has bound one.
type ContextProject struct {
	ID  string
	Key string
}

// WorkspaceProjects returns the projects of the workspace with id workspaceID
// that are not archived, with their context keys, in id order. The id is
// matched alone: a caller holding a slug resolves it to the workspace's id
// first, so a slug that spells another workspace's id reads nothing of it.
func (r LedgerReads) WorkspaceProjects(ctx context.Context, workspaceID string) ([]ContextProject, error) {
	rows, err := r.q.QueryContext(ctx, `
		SELECT id, context_key FROM projects
		WHERE archived = FALSE AND workspace_id = $1
		ORDER BY id`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list the projects of workspace %s: %w", workspaceID, err)
	}
	defer rows.Close()
	var out []ContextProject
	for rows.Next() {
		var p ContextProject
		if err := rows.Scan(&p.ID, &p.Key); err != nil {
			return nil, fmt.Errorf("list the projects of workspace %s: %w", workspaceID, err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UntrustedServerWorkspaces returns the workspaces whose projects hold an
// object under the server's writer name that no reader admits as the
// server's. One is an object in log/bowrain/ or judged/ with no pusher and no
// server mark, written before the server marked its own objects or forged by
// a claim token's push. The other is a segment carrying the server's mark
// that holds an operation outside the closed set of system writes
// (platstore.SystemOp), such as a seed recorded before the server stopped
// seeding rows, or a terms write that is no scan filing. The rows of those
// workspaces are rebuilt from admitted, judged operations alone. One row per
// workspace.
func (s *PostgresStore) UntrustedServerWorkspaces(ctx context.Context) ([]string, error) {
	// The kinds in the pattern are platstore.SystemOpKind's. A terms write is
	// a system write only by its content, which the second query reads.
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT p.workspace_id FROM projects p
		  WHERE p.workspace_id <> '' AND EXISTS (
		    SELECT 1 FROM context_objects co
		     WHERE co.project_id = p.id AND (
		       (NOT co.pushed_server
		         AND co.pushed_by = '' AND co.pushed_tool = '' AND co.pushed_claim = ''
		         AND (co.name LIKE 'log/bowrain/%' OR co.name LIKE 'judged/%'))
		       OR (co.pushed_server AND co.name LIKE 'log/bowrain/%'
		         AND convert_from(co.data, 'UTF8') ~ '"kind":"(?!(gate\.verdict|project\.create|context\.establish|terms\.write)")')))
		  ORDER BY p.workspace_id`)
	if err != nil {
		return nil, fmt.Errorf("list the workspaces holding untrusted server objects: %w", err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	var out []string
	for rows.Next() {
		var ws string
		if err := rows.Scan(&ws); err != nil {
			return nil, fmt.Errorf("list the workspaces holding untrusted server objects: %w", err)
		}
		seen[ws] = true
		out = append(out, ws)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the workspaces holding untrusted server objects: %w", err)
	}
	terms, err := s.db.QueryContext(ctx,
		`SELECT p.workspace_id, co.data FROM projects p
		   JOIN context_objects co ON co.project_id = p.id
		  WHERE p.workspace_id <> '' AND co.pushed_server AND co.name LIKE 'log/bowrain/%'
		    AND convert_from(co.data, 'UTF8') LIKE '%"kind":"terms.write"%'`)
	if err != nil {
		return nil, fmt.Errorf("list the workspaces holding untrusted server objects: %w", err)
	}
	defer terms.Close()
	for terms.Next() {
		var ws string
		var data []byte
		if err := terms.Scan(&ws, &data); err != nil {
			return nil, fmt.Errorf("list the workspaces holding untrusted server objects: %w", err)
		}
		if !seen[ws] && !storeutil.SystemSegment(data) {
			seen[ws] = true
			out = append(out, ws)
		}
	}
	if err := terms.Err(); err != nil {
		return nil, fmt.Errorf("list the workspaces holding untrusted server objects: %w", err)
	}
	slices.Sort(out)
	return out, nil
}
