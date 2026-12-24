package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/neokapi/neokapi/bowrain/storekey"
)

// DigestFrequency controls how often digest emails are sent.
type DigestFrequency string

const (
	DigestDaily  DigestFrequency = "daily"
	DigestWeekly DigestFrequency = "weekly"
	DigestOff    DigestFrequency = "off"
)

// DigestSettings holds per-user digest email configuration.
type DigestSettings struct {
	UserID      string          `json:"user_id"`
	WorkspaceID string          `json:"workspace_id"`
	Frequency   DigestFrequency `json:"frequency"`
	QuietStart  string          `json:"quiet_start,omitempty"` // HH:MM format, e.g. "22:00"
	QuietEnd    string          `json:"quiet_end,omitempty"`   // HH:MM format, e.g. "08:00"
	Timezone    string          `json:"timezone,omitempty"`    // IANA timezone, e.g. "America/New_York"
}

// DefaultDigestSettings are the settings of a person who chose none. They get no
// digest.
func DefaultDigestSettings(userID, workspaceID string) *DigestSettings {
	return &DigestSettings{
		UserID:      userID,
		WorkspaceID: workspaceID,
		Frequency:   DigestOff,
		Timezone:    "UTC",
	}
}

// DigestState tracks when the last digest was sent for a user.
type DigestState struct {
	UserID      string    `json:"user_id"`
	WorkspaceID string    `json:"workspace_id"`
	Frequency   string    `json:"frequency"`
	LastSentAt  time.Time `json:"last_sent_at"`
}

// DigestStore persists digest settings and state. Its callers name a workspace
// by id, and the rows are stored under its key (storekey).
type DigestStore struct {
	db *sql.DB
}

// NewDigestStore creates a PostgreSQL-backed digest store.
func NewDigestStore(db *sql.DB) *DigestStore {
	return &DigestStore{db: db}
}

// GetSettings returns the digest settings for a user in a workspace.
// Returns defaults if not explicitly configured.
func (s *DigestStore) GetSettings(ctx context.Context, userID, workspaceID string) (*DigestSettings, error) {
	key, err := storekey.Of(ctx, storekey.In(s.db), workspaceID)
	if err != nil {
		return nil, err
	}
	ds := DigestSettings{UserID: userID, WorkspaceID: workspaceID}
	var freq string
	err = s.db.QueryRowContext(ctx,
		`SELECT frequency, quiet_start, quiet_end, timezone
		 FROM digest_settings WHERE user_id = $1 AND workspace_id = $2`,
		userID, key.String()).Scan(&freq, &ds.QuietStart, &ds.QuietEnd, &ds.Timezone)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultDigestSettings(userID, workspaceID), nil
	}
	if err != nil {
		return nil, err
	}
	ds.Frequency = DigestFrequency(freq)
	return &ds, nil
}

// UpsertSettings saves digest settings, creating or updating as needed.
func (s *DigestStore) UpsertSettings(ctx context.Context, ds *DigestSettings) error {
	key, err := storekey.Of(ctx, storekey.In(s.db), ds.WorkspaceID)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO digest_settings (user_id, workspace_id, frequency, quiet_start, quiet_end, timezone)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (user_id, workspace_id)
		 DO UPDATE SET frequency = $3, quiet_start = $4, quiet_end = $5, timezone = $6`,
		ds.UserID, key.String(), string(ds.Frequency), ds.QuietStart, ds.QuietEnd, ds.Timezone)
	return err
}

// ListUsersWithFrequency returns all user/workspace pairs with a specific digest
// frequency. The settings of a workspace that is gone are left out.
func (s *DigestStore) ListUsersWithFrequency(ctx context.Context, frequency DigestFrequency) ([]DigestSettings, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT user_id, workspace_id, frequency, quiet_start, quiet_end, timezone
		 FROM digest_settings WHERE frequency = $1`, string(frequency))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var settings []DigestSettings
	var keys []string
	for rows.Next() {
		var ds DigestSettings
		var freq string
		if err := rows.Scan(&ds.UserID, &ds.WorkspaceID, &freq, &ds.QuietStart, &ds.QuietEnd, &ds.Timezone); err != nil {
			return nil, err
		}
		ds.Frequency = DigestFrequency(freq)
		settings = append(settings, ds)
		keys = append(keys, ds.WorkspaceID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	owners, err := storekey.Owners(ctx, s.db, keys)
	if err != nil {
		return nil, err
	}
	kept := settings[:0]
	for _, ds := range settings {
		if owner, ok := owners[ds.WorkspaceID]; ok {
			ds.WorkspaceID = owner.ID
			kept = append(kept, ds)
		}
	}
	return kept, nil
}

// GetState returns when the last digest was sent to a user in a workspace, at a
// frequency. LastSentAt is zero when none was sent.
func (s *DigestStore) GetState(ctx context.Context, userID, workspaceID, frequency string) (*DigestState, error) {
	key, err := storekey.Of(ctx, storekey.In(s.db), workspaceID)
	if err != nil {
		return nil, err
	}
	ds := DigestState{UserID: userID, WorkspaceID: workspaceID, Frequency: frequency}
	err = s.db.QueryRowContext(ctx,
		`SELECT last_sent_at
		 FROM digest_state WHERE user_id = $1 AND workspace_id = $2 AND frequency = $3`,
		userID, key.String(), frequency).Scan(&ds.LastSentAt)
	if errors.Is(err, sql.ErrNoRows) {
		return &ds, nil
	}
	if err != nil {
		return nil, err
	}
	ds.LastSentAt = ds.LastSentAt.UTC()
	return &ds, nil
}

// UpdateState records when a digest was last sent.
func (s *DigestStore) UpdateState(ctx context.Context, userID, workspaceID, frequency string, sentAt time.Time) error {
	key, err := storekey.Of(ctx, storekey.In(s.db), workspaceID)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO digest_state (user_id, workspace_id, frequency, last_sent_at)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (user_id, workspace_id, frequency)
		 DO UPDATE SET last_sent_at = $4`,
		userID, key.String(), frequency, sentAt.UTC().Format(time.RFC3339))
	return err
}

// IsInQuietHours checks if the current time falls within the user's quiet hours.
func (s *DigestStore) IsInQuietHours(ds *DigestSettings, now time.Time) bool {
	if ds.QuietStart == "" || ds.QuietEnd == "" {
		return false
	}

	loc, err := time.LoadLocation(ds.Timezone)
	if err != nil {
		return false
	}

	localNow := now.In(loc)
	localHHMM := localNow.Format("15:04")

	// Handle overnight ranges (e.g. 22:00 - 08:00)
	if ds.QuietStart > ds.QuietEnd {
		return localHHMM >= ds.QuietStart || localHHMM < ds.QuietEnd
	}
	return localHHMM >= ds.QuietStart && localHHMM < ds.QuietEnd
}
