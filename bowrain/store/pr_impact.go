package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// PRImpactHeadStore records, per pull request, the head commit of its latest
// push. A pull request's impact report runs on whichever server instance
// received the webhook, so the latest head is kept here rather than in one
// process: a report for any other head has been superseded and stops.
type PRImpactHeadStore struct {
	db *sql.DB
}

// NewPRImpactHeadStore returns the store over the server's PostgreSQL
// database.
func NewPRImpactHeadStore(db *sql.DB) *PRImpactHeadStore {
	return &PRImpactHeadStore{db: db}
}

// Note records sha as the latest head of a pull request.
func (s *PRImpactHeadStore) Note(ctx context.Context, repo string, number int, sha string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pr_impact_heads (repo, pr_number, head_sha) VALUES ($1, $2, $3)
		 ON CONFLICT (repo, pr_number) DO UPDATE SET head_sha = EXCLUDED.head_sha, updated_at = NOW()`,
		repo, number, sha)
	if err != nil {
		return fmt.Errorf("note pull request head %s#%d: %w", repo, number, err)
	}
	return nil
}

// Latest returns the latest head recorded for a pull request, or "" when none
// is.
func (s *PRImpactHeadStore) Latest(ctx context.Context, repo string, number int) (string, error) {
	var sha string
	err := s.db.QueryRowContext(ctx,
		`SELECT head_sha FROM pr_impact_heads WHERE repo = $1 AND pr_number = $2`, repo, number).Scan(&sha)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read pull request head %s#%d: %w", repo, number, err)
	}
	return sha, nil
}

// SetComment records the id of the report comment the server created for a
// pull request. It is the one comment later reports edit.
func (s *PRImpactHeadStore) SetComment(ctx context.Context, repo string, number int, commentID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE pr_impact_heads SET comment_id = $3 WHERE repo = $1 AND pr_number = $2`,
		repo, number, commentID)
	if err != nil {
		return fmt.Errorf("record pull request comment %s#%d: %w", repo, number, err)
	}
	return nil
}

// Comment returns the id of the report comment recorded for a pull request,
// or 0 when none is.
func (s *PRImpactHeadStore) Comment(ctx context.Context, repo string, number int) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT comment_id FROM pr_impact_heads WHERE repo = $1 AND pr_number = $2`, repo, number).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read pull request comment %s#%d: %w", repo, number, err)
	}
	return id, nil
}

// Forget drops a closed pull request's record.
func (s *PRImpactHeadStore) Forget(ctx context.Context, repo string, number int) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM pr_impact_heads WHERE repo = $1 AND pr_number = $2`, repo, number)
	if err != nil {
		return fmt.Errorf("forget pull request head %s#%d: %w", repo, number, err)
	}
	return nil
}
