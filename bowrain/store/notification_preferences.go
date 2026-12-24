package store

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/neokapi/neokapi/bowrain/storekey"
)

// NotificationCategory groups notification types for preference management.
type NotificationCategory string

const (
	CategoryTask       NotificationCategory = "task"
	CategoryReview     NotificationCategory = "review"
	CategoryQuality    NotificationCategory = "quality"
	CategoryAutomation NotificationCategory = "automation"
	CategoryMention    NotificationCategory = "mention"
	CategoryProject    NotificationCategory = "project"
	CategorySystem     NotificationCategory = "system"
)

// SendsEmail reports whether Bowrain sends emails of the category. A person can
// turn those off. WantsEmail refuses an email of any other category, so a
// category that gains one belongs here.
func (c NotificationCategory) SendsEmail() bool {
	switch c {
	case CategoryTask, CategoryQuality, CategoryAutomation:
		return true
	default:
		return false
	}
}

// NotificationPreference defines channel settings for a notification category.
type NotificationPreference struct {
	UserID      string
	WorkspaceID string
	Category    NotificationCategory
	Web         bool
	Email       bool
	Push        bool
	Desktop     bool
}

// DefaultPreferences returns the default notification preferences for all categories.
func DefaultPreferences(userID, workspaceID string) []NotificationPreference {
	return []NotificationPreference{
		{userID, workspaceID, CategoryTask, true, true, true, true},
		{userID, workspaceID, CategoryReview, true, false, false, true},
		{userID, workspaceID, CategoryQuality, true, true, false, true},
		{userID, workspaceID, CategoryAutomation, true, true, false, false},
		{userID, workspaceID, CategoryMention, true, true, true, true},
		{userID, workspaceID, CategoryProject, true, false, false, false},
		{userID, workspaceID, CategorySystem, true, true, false, false},
	}
}

// PreferenceStore persists notification preferences. Its callers name a
// workspace by id, and the rows are stored under its key (storekey).
type PreferenceStore struct {
	db *sql.DB
}

// NewPreferenceStore creates a PostgreSQL-backed preference store.
func NewPreferenceStore(db *sql.DB) *PreferenceStore {
	return &PreferenceStore{db: db}
}

// List returns all notification preferences for a user in a workspace.
// Returns defaults for categories not explicitly configured.
func (s *PreferenceStore) List(ctx context.Context, userID, workspaceID string) ([]NotificationPreference, error) {
	key, err := storekey.Of(ctx, storekey.In(s.db), workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT category, channel_web, channel_email, channel_push, channel_desktop
		 FROM notification_preferences
		 WHERE user_id = $1 AND workspace_id = $2`,
		userID, key.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	stored := make(map[NotificationCategory]NotificationPreference)
	for rows.Next() {
		p := NotificationPreference{UserID: userID, WorkspaceID: workspaceID}
		var cat string
		if err := rows.Scan(&cat, &p.Web, &p.Email, &p.Push, &p.Desktop); err != nil {
			return nil, err
		}
		p.Category = NotificationCategory(cat)
		stored[p.Category] = p
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Merge with defaults.
	defaults := DefaultPreferences(userID, workspaceID)
	result := make([]NotificationPreference, 0, len(defaults))
	for _, d := range defaults {
		if s, ok := stored[d.Category]; ok {
			result = append(result, s)
		} else {
			result = append(result, d)
		}
	}

	return result, nil
}

// Get returns the preference for a specific category. Returns the default if not explicitly set.
func (s *PreferenceStore) Get(ctx context.Context, userID, workspaceID string, category NotificationCategory) (*NotificationPreference, error) {
	prefs, err := s.List(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	for _, p := range prefs {
		if p.Category == category {
			return &p, nil
		}
	}
	// Return a default.
	for _, d := range DefaultPreferences(userID, workspaceID) {
		if d.Category == category {
			return &d, nil
		}
	}
	return &NotificationPreference{UserID: userID, WorkspaceID: workspaceID, Category: category, Web: true, Desktop: true}, nil
}

// WantsEmail reports whether a user takes the emails of a category in the
// workspace with the id. A deployment that keeps no preferences has a nil
// store, and there everyone does. A preference that cannot be read counts as a
// no, because it may be one and the notification is in the app all the same.
func (s *PreferenceStore) WantsEmail(ctx context.Context, userID, workspaceID string, category NotificationCategory) bool {
	if !category.SendsEmail() {
		slog.ErrorContext(ctx, "no email sent: its category has no switch", "category", category)
		return false
	}
	if s == nil {
		return true
	}
	if workspaceID == "" {
		slog.WarnContext(ctx, "no email sent: the workspace whose preference holds is not known",
			"category", category, "user_id", userID)
		return false
	}
	pref, err := s.Get(ctx, userID, workspaceID, category)
	if err != nil {
		slog.WarnContext(ctx, "no email sent: the preference could not be read",
			"category", category, "user_id", userID, "workspace_id", workspaceID, "error", err)
		return false
	}
	return pref.Email
}

// Upsert saves a notification preference, creating or updating as needed.
func (s *PreferenceStore) Upsert(ctx context.Context, p *NotificationPreference) error {
	return s.BulkUpsert(ctx, []NotificationPreference{*p})
}

// BulkUpsert saves multiple preferences in a transaction.
func (s *PreferenceStore) BulkUpsert(ctx context.Context, prefs []NotificationPreference) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	keys := map[string]storekey.Key{}
	for _, p := range prefs {
		key, ok := keys[p.WorkspaceID]
		if !ok {
			if key, err = storekey.Of(ctx, storekey.In(tx), p.WorkspaceID); err != nil {
				return err
			}
			keys[p.WorkspaceID] = key
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO notification_preferences (user_id, workspace_id, category, channel_web, channel_email, channel_push, channel_desktop)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)
			 ON CONFLICT (user_id, workspace_id, category)
			 DO UPDATE SET channel_web = $4, channel_email = $5, channel_push = $6, channel_desktop = $7`,
			p.UserID, key.String(), string(p.Category),
			p.Web, p.Email, p.Push, p.Desktop)
		if err != nil {
			return err
		}
	}

	return tx.Commit()
}
