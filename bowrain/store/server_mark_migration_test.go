package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
)

// Version 74 adds the claim and the server's mark to context objects and
// marks no existing row: an object stored with no pusher before it, under the
// server's writer name or in judged/, may be a claim token's forgery, so it
// gains no authorship. Running the migration again changes nothing.
func TestMigrations_ServerMark74MarksNoExistingRow(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)

	_, err := s.db.ExecContext(ctx, `ALTER TABLE context_objects DROP COLUMN pushed_claim`)
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, `ALTER TABLE context_objects DROP COLUMN pushed_server`)
	require.NoError(t, err)
	rows := []struct{ name, pushedBy string }{
		{"log/bowrain/000000000000000000000001.jsonl", ""},
		{"judged/bowrain/000000000000000000000002.json", ""},
		{"log/bowrain/000000000000000000000003.jsonl", "ann"},
		{"log/w1/000000000000000000000004.jsonl", ""},
	}
	for _, r := range rows {
		_, err := s.db.ExecContext(ctx,
			`INSERT INTO context_objects (project_id, name, data, sha256, pushed_by) VALUES ($1, $2, '', '', $3)`,
			p.ID, r.name, r.pushedBy)
		require.NoError(t, err)
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM store_schema_migrations WHERE version >= 74`)
	require.NoError(t, err)

	for range 2 {
		require.NoError(t, storage.MigratePostgresNS(s.db, "store_schema_migrations", Migrations))
	}

	want := map[string]platstore.Pusher{
		rows[0].name: {},
		rows[1].name: {},
		rows[2].name: platstore.Member("ann"),
		rows[3].name: {},
	}
	for name, pusher := range want {
		obj, err := s.GetContextObject(ctx, p.ID, name)
		require.NoError(t, err)
		assert.Equal(t, pusher, obj.PushedBy, name)
	}
}
