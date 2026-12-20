package workspace

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/storage"
)

// A log written before operations carried the received mark gets it from the
// origin each payload records, so what an earlier pull wrote stops waiting to
// be pushed once the log is migrated.
func TestReceivedMigrationMarksWhatEarlierPullsWrote(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "workspace.db")
	db, err := storage.OpenWith(path, storage.ProjectOptions())
	require.NoError(t, err)
	require.NoError(t, storage.Migrate(db, opsMigrationsTable, opsMigrations[:5]))
	rows := []struct{ id, kind, payload string }{
		{"01-venue-decision", "decision.record", `{"steps":[{"entries":[{"id":"u1","origin":"venue"}]}]}`},
		{"02-local-decision", "decision.record", `{"steps":[{"entries":[{"id":"u2","origin":"local"}]}]}`},
		{"03-pull-edit", "content.edit", `{"origin":{"by":"pull"},"doc":{}}`},
		{"04-local-edit", "content.edit", `{"origin":{"by":"ksed"},"doc":{}}`},
		{"05-pull-terms", "terms.write", `{"origin":{"by":"pull"},"steps":[]}`},
		{"06-no-payload", "project.register", ``},
	}
	for _, r := range rows {
		var payload any
		if r.payload != "" {
			payload = []byte(r.payload)
		}
		_, err := db.ExecContext(t.Context(),
			`INSERT INTO workspace_ops (id, project, kind, payload, at) VALUES (?, 'prj', ?, ?, '2026-12-01T00:00:00Z')`,
			r.id, r.kind, payload)
		require.NoError(t, err)
	}

	require.NoError(t, storage.Migrate(db, opsMigrationsTable, opsMigrations))
	got := map[string]bool{}
	q, err := db.QueryContext(t.Context(), `SELECT id, received FROM workspace_ops`)
	require.NoError(t, err)
	for q.Next() {
		var id string
		var received bool
		require.NoError(t, q.Scan(&id, &received))
		got[id] = received
	}
	require.NoError(t, q.Err())
	require.NoError(t, db.Close())
	assert.Equal(t, map[string]bool{
		"01-venue-decision": true,
		"02-local-decision": false,
		"03-pull-edit":      true,
		"04-local-edit":     false,
		"05-pull-terms":     true,
		"06-no-payload":     false,
	}, got)
}
