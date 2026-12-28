package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
)

// Version 127 adds the column that a merge compares. An edit of a note on the
// parent after the branch and before the migration still stops the merge, and a
// parent without such an edit merges. The migration writes one row for a branch,
// so that a large table is not locked for long.
func TestMigrations_AnnotationStamp127KeepsWhatChangedSinceABranch(t *testing.T) {
	for name, changed := range map[string]bool{"an edit since the branch": true, "no edit since": false} {
		t.Run(name, func(t *testing.T) {
			s, p := textOnMain(t)
			ctx := t.Context()
			for _, q := range []string{
				`ALTER TABLE annotations DROP COLUMN written_xid`,
				`DROP TRIGGER annotations_written_xid ON annotations`,
				`DELETE FROM store_schema_migrations WHERE version >= 127`,
			} {
				_, err := s.db.ExecContext(ctx, q)
				require.NoError(t, err)
			}
			_, err := s.db.ExecContext(ctx, `INSERT INTO annotations (project_id, stream, block_id, kind, payload)
				SELECT project_id, stream, id, 'note', '[]' FROM blocks WHERE project_id = $1 AND stream = 'main'`, p.ID)
			require.NoError(t, err)

			// The branch of a server before version 127 has the same record of
			// its parent, so the column is there only while it is created.
			_, err = s.db.ExecContext(ctx, `ALTER TABLE annotations ADD COLUMN written_xid xid8 NOT NULL DEFAULT '0'`)
			require.NoError(t, err)
			require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
			_, err = s.db.ExecContext(ctx, `ALTER TABLE annotations DROP COLUMN written_xid`)
			require.NoError(t, err)
			if changed {
				res, err := s.db.ExecContext(ctx, `UPDATE annotations SET payload = '["other"]' WHERE project_id = $1 AND stream = 'main'`, p.ID)
				require.NoError(t, err)
				n, err := res.RowsAffected()
				require.NoError(t, err)
				require.EqualValues(t, 2, n)
			}

			require.NoError(t, storage.MigratePostgresNS(s.db, "store_schema_migrations", Migrations))

			var written int
			require.NoError(t, s.db.QueryRowContext(ctx, `SELECT count(*) FROM annotations WHERE stream = 'main' AND written_xid <> '0'`).Scan(&written))
			if changed {
				assert.Equal(t, 1, written)
				assertMergeRefused(t, s, p.ID)
				return
			}
			assert.Zero(t, written)
			_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
			assert.NoError(t, err)
		})
	}
}
