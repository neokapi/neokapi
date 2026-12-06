package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// GetProjectGovernance implements platstore.GovernanceReader.
func (s *PostgresStore) GetProjectGovernance(ctx context.Context, projectID, stream string) (*platstore.ProjectGovernance, error) {
	return getProjectGovernance(ctx, s.db, projectID, stream)
}

func getProjectGovernance(ctx context.Context, q Runner, projectID, stream string) (*platstore.ProjectGovernance, error) {
	g := platstore.ProjectGovernance{ProjectID: projectID, Stream: storeutil.DefaultStream(stream)}
	err := q.QueryRowContext(ctx,
		`SELECT digest, document, pushed_by, pushed_at FROM project_governance WHERE project_id = $1 AND stream = $2`,
		projectID, g.Stream).Scan(&g.Digest, &g.Document, &g.PushedBy, &g.PushedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the governance of project %s: %w", projectID, err)
	}
	g.PushedAt = g.PushedAt.UTC()
	return &g, nil
}

// LockProjectGovernance implements platstore.GovernanceWriter. It takes a
// transaction-scoped advisory lock on the stream's governance, so two pushes
// that replace it, including the stream's first document, which has no row
// to lock, take turns, then reads the digest the stream holds.
func (a pushApply) LockProjectGovernance(ctx context.Context, projectID, stream string) (string, error) {
	stream = storeutil.DefaultStream(stream)
	if _, err := a.tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('project_governance:' || $1 || ':' || $2, 0))`, projectID, stream); err != nil {
		return "", fmt.Errorf("lock the governance of project %s: %w", projectID, err)
	}
	var digest string
	err := a.tx.QueryRowContext(ctx,
		`SELECT digest FROM project_governance WHERE project_id = $1 AND stream = $2`, projectID, stream).Scan(&digest)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the governance of project %s: %w", projectID, err)
	}
	return digest, nil
}

// PutProjectGovernance replaces the stream's governance document on the
// push's transaction (platstore.GovernanceWriter).
func (a pushApply) PutProjectGovernance(ctx context.Context, g *platstore.ProjectGovernance) error {
	if g == nil || g.ProjectID == "" || g.Digest == "" || len(g.Document) == 0 {
		return errors.New("put governance: a document needs a project, a digest and its bytes")
	}
	if _, err := a.tx.ExecContext(ctx,
		`INSERT INTO project_governance (project_id, stream, digest, document, pushed_by, pushed_at)
		 VALUES ($1, $2, $3, $4, $5, NOW())
		 ON CONFLICT (project_id, stream) DO UPDATE
		 SET digest = EXCLUDED.digest, document = EXCLUDED.document,
		     pushed_by = EXCLUDED.pushed_by, pushed_at = EXCLUDED.pushed_at`,
		g.ProjectID, storeutil.DefaultStream(g.Stream), g.Digest, g.Document, g.PushedBy); err != nil {
		return fmt.Errorf("put the governance of project %s: %w", g.ProjectID, err)
	}
	return nil
}
