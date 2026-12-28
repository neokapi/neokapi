//go:build integration

package migrations_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/migrations"
)

// A connector that synced before the record of an import counts as imported,
// so its next sync has its files read for names and terms. One that never
// synced has its first import before it.
func TestUpgradeCountsASyncedConnectorAsImported(t *testing.T) {
	db := databaseBeforeStoreVersion(t, 125)
	ctx := t.Context()
	for id, lastSync := range map[string]string{"synced": "2026-12-20T08:00:00Z", "new": ""} {
		_, err := db.ExecContext(ctx,
			`INSERT INTO connector_configs (id, workspace_id, type, name, config, created_at, updated_at, last_sync_at)
			 VALUES ($1, 'ws-acme', 'forge', $1, '{}', '2026-12-19T08:00:00Z', '2026-12-19T08:00:00Z', $2)`, id, lastSync)
		require.NoError(t, err)
	}

	require.NoError(t, migrations.Apply(db, nil))

	importedAt := func(id string) (at string) {
		t.Helper()
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT imported_at FROM connector_configs WHERE workspace_id = 'ws-acme' AND id = $1`, id).Scan(&at))
		return at
	}
	assert.Equal(t, "2026-12-20T08:00:00Z", importedAt("synced"))
	assert.Empty(t, importedAt("new"))
}
