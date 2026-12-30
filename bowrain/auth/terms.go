package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// TermsAcceptance is a version of the terms of service that a person accepted.
type TermsAcceptance struct {
	Version    string
	AcceptedAt time.Time
}

// TermsStore keeps which versions of the terms of service each person accepted. The
// record is deleted with the account.
type TermsStore interface {
	// AcceptTerms records that a person accepts a version now. When they accepted it
	// before, the earlier time stays.
	AcceptTerms(ctx context.Context, userID, version string) error
	// AcceptedTerms returns the version that the person accepted last, or nil when they
	// accepted none.
	AcceptedTerms(ctx context.Context, userID string) (*TermsAcceptance, error)
}

var _ TermsStore = (*PostgresAuthStore)(nil)

// AcceptTerms implements TermsStore.
func (s *PostgresAuthStore) AcceptTerms(ctx context.Context, userID, version string) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO user_terms (user_id, version, accepted_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		userID, version, time.Now().UTC()); err != nil {
		return fmt.Errorf("record the accepted terms: %w", err)
	}
	return nil
}

// AcceptedTerms implements TermsStore.
func (s *PostgresAuthStore) AcceptedTerms(ctx context.Context, userID string) (*TermsAcceptance, error) {
	var a TermsAcceptance
	err := s.db.QueryRowContext(ctx,
		`SELECT version, accepted_at FROM user_terms WHERE user_id = $1 ORDER BY accepted_at DESC LIMIT 1`, userID).
		Scan(&a.Version, &a.AcceptedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the accepted terms: %w", err)
	}
	return &a, nil
}
