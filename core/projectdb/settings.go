package projectdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/storage"
)

// A project setting is a team choice about the project that is neither content
// nor governance: a saved view of it, say. It lives in the context store, where
// every checkout of the project reads one answer.
//
// A setting is one value under a name, in the project_setting table. The table
// is a projection of the operation log: core/projector writes it from
// settings.write operations, so a setting travels with the log between
// machines and to a hosted venue. This package reads it; the caller owns the
// value's encoding.

// SettingSavedFilters holds the saved filters a project's team shares: named
// narrowings of the project to some collections, paths and languages. The
// desktop app writes it, as a JSON array.
const SettingSavedFilters = "saved-filters"

// SettingsTable is the table project settings are kept in.
const SettingsTable = "project_setting"

// settingsMigrations create the settings table. They run on the context store
// when it opens, and on a context database bound without a project store
// (MigrateSettings).
var settingsMigrations = []storage.Migration{{
	Version:     1,
	Description: "project settings",
	SQL: `
CREATE TABLE IF NOT EXISTS project_setting (
    name  TEXT PRIMARY KEY,
    value TEXT NOT NULL
);`,
}}

// settingsMigrationsTable is the ledger of settingsMigrations.
const settingsMigrationsTable = "project_setting_migrations"

// MigrateSettings brings the settings table of a context database up to date.
func MigrateSettings(raw *storage.DB) error {
	if err := storage.Migrate(raw, settingsMigrationsTable, settingsMigrations); err != nil {
		return fmt.Errorf("projectdb: migrate project settings: %w", err)
	}
	return nil
}

// Setting reads one project setting. ok is false when it was never written.
// Returns ErrNoStore once the handle is closed.
func (d *DB) Setting(ctx context.Context, name string) (value string, ok bool, err error) {
	if d.context == nil {
		return "", false, ErrNoStore
	}
	err = d.context.QueryRowContext(ctx, `SELECT value FROM project_setting WHERE name = ?`, name).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("projectdb: read setting %q: %w", name, err)
	}
	return value, true, nil
}

// Settings reads every project setting whose name starts with prefix, by
// name. An empty prefix reads them all.
func (d *DB) Settings(ctx context.Context, prefix string) (map[string]string, error) {
	if d.context == nil {
		return nil, ErrNoStore
	}
	rows, err := d.context.QueryContext(ctx,
		`SELECT name, value FROM project_setting WHERE substr(name, 1, ?) = ?`, len(prefix), prefix)
	if err != nil {
		return nil, fmt.Errorf("projectdb: read settings %q: %w", prefix, err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return nil, fmt.Errorf("projectdb: read settings %q: %w", prefix, err)
		}
		if strings.HasPrefix(name, prefix) {
			out[name] = value
		}
	}
	return out, rows.Err()
}
