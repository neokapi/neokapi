package store

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/core/workspace"
)

// Each answer about a rule changes the project's terms with it. A project that
// was here before that can hold answers that changed none, and
// projects.rules_carried_at is NULL until somebody has carried them out
// (admission.CarryOutPast).

// UncarriedProject is a project whose earlier answers about rules wait to be
// carried out.
type UncarriedProject struct {
	ID          string
	WorkspaceID string
	Key         workspace.ProjectKey
}

// UncarriedProjects lists up to limit of them, archived ones included, in the
// order of their ids, from the one that follows after.
func (s *PostgresStore) UncarriedProjects(ctx context.Context, after string, limit int) ([]UncarriedProject, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, workspace_id, context_key FROM projects
		WHERE rules_carried_at IS NULL AND context_key <> '' AND id > $1
		ORDER BY id LIMIT $2`, after, limit)
	if err != nil {
		return nil, fmt.Errorf("list the projects whose rules wait to be carried out: %w", err)
	}
	defer rows.Close()
	var out []UncarriedProject
	for rows.Next() {
		var p UncarriedProject
		if err := rows.Scan(&p.ID, &p.WorkspaceID, &p.Key); err != nil {
			return nil, fmt.Errorf("list the projects whose rules wait to be carried out: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// RulesCarriedOut reports on q whether the project's earlier answers are carried
// out.
func RulesCarriedOut(ctx context.Context, q Runner, projectID string) (bool, error) {
	var carried bool
	if err := q.QueryRowContext(ctx,
		`SELECT rules_carried_at IS NOT NULL FROM projects WHERE id = $1`, projectID).Scan(&carried); err != nil {
		return false, fmt.Errorf("read whether the rules of project %s are carried out: %w", projectID, err)
	}
	return carried, nil
}

// SetRulesCarriedOut records on q that they are.
func SetRulesCarriedOut(ctx context.Context, q Runner, projectID string) error {
	if _, err := q.ExecContext(ctx, `UPDATE projects SET rules_carried_at = NOW() WHERE id = $1`, projectID); err != nil {
		return fmt.Errorf("record that the rules of project %s are carried out: %w", projectID, err)
	}
	return nil
}
