package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/neokapi/neokapi/core/id"
)

// A coordinate is minted by the recipe and by nothing else. An approved axis is
// therefore not real until kapi.yaml says so and a push carries it, and this is
// the proposal in between: one row per recipe field an approval wants set,
// waiting for the next pull to write it into the working tree where git reviews
// it.
//
// It is deliberately NOT a registry of axes. A row exists to become a recipe
// line and is spent when applied; nothing reads it to decide what a project's
// context space IS. That question is answered from the collections a push
// reconciled — the recipe's own account of itself.

// PendingRecipeChangeStatus tracks whether the working tree has taken the change.
type PendingRecipeChangeStatus string

const (
	// RecipeChangePending is waiting for a pull to apply it.
	RecipeChangePending PendingRecipeChangeStatus = "pending"
	// RecipeChangeApplied has been written into a working tree.
	RecipeChangeApplied PendingRecipeChangeStatus = "applied"
)

// PendingRecipeChange is one recipe field an approval wants set, carried in the
// shape a kapi apply recipe entry already uses: a dotted path and a JSON value.
// The client hands these to the same setRecipeField the local fix loop uses, so
// there is one allowlist and one writer rather than two that can disagree.
type PendingRecipeChange struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	ProjectID   string          `json:"project_id"`
	Path        string          `json:"path"`
	Value       json.RawMessage `json:"value"`
	// Was is what the field held before the change, as JSON, or before the
	// first of the changes this one adds up when no working tree took them in
	// between. With it a pull brings the change into a kapi.yaml that was
	// edited too. It is empty where nobody recorded it.
	Was       json.RawMessage           `json:"was,omitempty"`
	Status    PendingRecipeChangeStatus `json:"status"`
	CreatedBy string                    `json:"created_by,omitempty"`
	CreatedAt time.Time                 `json:"created_at"`
	AppliedAt *time.Time                `json:"applied_at,omitempty"`
}

// ProposeRecipeChange records one pending recipe field for a project.
//
// Idempotent by path: approving the same axis twice restates the same recipe
// line rather than queueing it again, and re-approving it at a different value
// replaces the pending one — the last decision is the one waiting to be
// applied, not a queue of them. The replaced change is part of the new one when
// the new one starts from it, so Was stays what the working tree last had.
func (s *PostgresStore) ProposeRecipeChange(ctx context.Context, ch *PendingRecipeChange) error {
	if ch.ID == "" {
		ch.ID = id.New()
	}
	if ch.Status == "" {
		ch.Status = RecipeChangePending
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO pending_recipe_changes AS p (id, workspace_id, project_id, path, value, was, status, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (project_id, path) WHERE status = 'pending'
		DO UPDATE SET value = EXCLUDED.value, created_by = EXCLUDED.created_by, created_at = NOW(),
			was = CASE WHEN p.value = EXCLUDED.was THEN p.was ELSE EXCLUDED.was END`,
		ch.ID, ch.WorkspaceID, ch.ProjectID, ch.Path, string(ch.Value), string(ch.Was), ch.Status, ch.CreatedBy)
	return err
}

// PendingRecipeChanges lists what a project's working tree has not yet taken,
// oldest first so a pull applies them in the order they were decided.
func (s *PostgresStore) PendingRecipeChanges(ctx context.Context, projectID string) ([]*PendingRecipeChange, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, workspace_id, project_id, path, value, was, status, created_by, created_at, applied_at
		FROM pending_recipe_changes
		WHERE project_id = $1 AND status = 'pending'
		ORDER BY created_at`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*PendingRecipeChange
	for rows.Next() {
		ch := &PendingRecipeChange{}
		var value, was string
		var appliedAt sql.NullTime
		if err := rows.Scan(&ch.ID, &ch.WorkspaceID, &ch.ProjectID, &ch.Path, &value, &was,
			&ch.Status, &ch.CreatedBy, &ch.CreatedAt, &appliedAt); err != nil {
			return nil, err
		}
		ch.Value = json.RawMessage(value)
		if was != "" {
			ch.Was = json.RawMessage(was)
		}
		if appliedAt.Valid {
			ch.AppliedAt = &appliedAt.Time
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// ErrRecipeChangeNotFound is returned when the project holds no recipe change
// with the id.
var ErrRecipeChangeNotFound = errors.New("kapi.yaml change not found")

// MarkRecipeChangeApplied records that a working tree took the project's
// change, so the next pull does not offer it again. Applying twice is harmless
// (setRecipeField reports no change when the value already matches), but a row
// that never settles would keep proposing a decision already made. A change
// the project does not hold is ErrRecipeChangeNotFound.
func (s *PostgresStore) MarkRecipeChangeApplied(ctx context.Context, projectID, changeID string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE pending_recipe_changes
		SET status = $1, applied_at = NOW()
		WHERE id = $2 AND project_id = $3 AND status = 'pending'`, RecipeChangeApplied, changeID, projectID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	// Nothing pending matched: an already-applied change of this project is
	// the retried pull converging; anything else is not the project's.
	var held bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM pending_recipe_changes WHERE id = $1 AND project_id = $2)`,
		changeID, projectID).Scan(&held); err != nil {
		return err
	}
	if !held {
		return ErrRecipeChangeNotFound
	}
	return nil
}
