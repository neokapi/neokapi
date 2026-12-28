package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// UsageData is a person's answer to the question whether Bowrain may send data
// about how they use it. The answer belongs to the account, so it counts in
// every browser, in the desktop app and on the server.
type UsageData struct {
	// Allowed is the answer, or nil while there is none.
	Allowed    *bool
	AnsweredAt *time.Time
	// TimesAsked is the number of sign-ins that showed the question.
	TimesAsked int
	// AskedSession is the last of those sign-ins (platauth.Claims.SessionID).
	AskedSession string
}

// maxUsageDataAsks is how many sign-ins may show the question to somebody who
// gives no answer: the first one, and one later.
const maxUsageDataAsks = 2

// MayAsk reports whether the sign-in sessionID may show the question.
func (u UsageData) MayAsk(sessionID string) bool {
	return u.Allowed == nil && u.TimesAsked < maxUsageDataAsks &&
		(u.TimesAsked == 0 || u.AskedSession != sessionID)
}

// UsageDataStore keeps the answers.
type UsageDataStore interface {
	// UsageDataOf returns the person's answer. A person who never saw the
	// question has the zero value.
	UsageDataOf(ctx context.Context, userID string) (UsageData, error)
	// AnswerUsageData stores the answer in place of an earlier one.
	AnswerUsageData(ctx context.Context, userID string, allowed bool) error
	// AskUsageData records that the sign-in sessionID shows the question. It
	// is false when that sign-in may not (UsageData.MayAsk), so of two pages
	// that open at the same time only one shows it.
	AskUsageData(ctx context.Context, userID, sessionID string) (bool, error)
}

var _ UsageDataStore = (*PostgresAuthStore)(nil)

// UsageDataOf implements UsageDataStore.
func (s *PostgresAuthStore) UsageDataOf(ctx context.Context, userID string) (UsageData, error) {
	var u UsageData
	err := s.db.QueryRowContext(ctx,
		`SELECT allowed, answered_at, times_asked, asked_session FROM user_usage_data WHERE user_id = $1`, userID).
		Scan(&u.Allowed, &u.AnsweredAt, &u.TimesAsked, &u.AskedSession)
	if errors.Is(err, sql.ErrNoRows) {
		return UsageData{}, nil
	}
	if err != nil {
		return UsageData{}, fmt.Errorf("read the answer about usage data: %w", err)
	}
	return u, nil
}

// AnswerUsageData implements UsageDataStore.
func (s *PostgresAuthStore) AnswerUsageData(ctx context.Context, userID string, allowed bool) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO user_usage_data (user_id, allowed, answered_at) VALUES ($1, $2, $3)
		 ON CONFLICT (user_id) DO UPDATE SET allowed = EXCLUDED.allowed, answered_at = EXCLUDED.answered_at`,
		userID, allowed, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("store the answer about usage data: %w", err)
	}
	return nil
}

// AskUsageData implements UsageDataStore.
func (s *PostgresAuthStore) AskUsageData(ctx context.Context, userID, sessionID string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO user_usage_data (user_id, times_asked, asked_session) VALUES ($1, 1, $2)
		 ON CONFLICT (user_id) DO UPDATE
		   SET times_asked = user_usage_data.times_asked + 1, asked_session = EXCLUDED.asked_session
		   WHERE user_usage_data.allowed IS NULL AND user_usage_data.times_asked < $3
		     AND (user_usage_data.times_asked = 0 OR user_usage_data.asked_session <> EXCLUDED.asked_session)`,
		userID, sessionID, maxUsageDataAsks)
	if err != nil {
		return false, fmt.Errorf("record the question about usage data: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// UsageDataConsent is the check that a sender of usage data makes for a person
// (analytics.Consent): true only for somebody who said yes.
func UsageDataConsent(s UsageDataStore) func(ctx context.Context, userID string) (bool, error) {
	return func(ctx context.Context, userID string) (bool, error) {
		u, err := s.UsageDataOf(ctx, userID)
		return err == nil && u.Allowed != nil && *u.Allowed, err
	}
}
