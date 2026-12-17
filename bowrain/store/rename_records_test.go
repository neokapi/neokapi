package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

// Every record that names a file by its path follows the file when it moves.
// At the new path the moving file's record stands, and a record of something
// the moving file has no record of is kept. The records of another stream, and
// the ones that name a path on main, stay when only a branch moves the file.
func TestRenameMovesTheRecordsThatNameAPath(t *testing.T) {
	for stream, onMain := range map[string]bool{"main": true, "feature": false} {
		t.Run(stream, func(t *testing.T) {
			ctx := t.Context()
			s := newTestStore(t)
			const pid = "rename-records"
			require.NoError(t, s.CreateProject(ctx, &platstore.Project{ID: pid, Name: "Rename", DefaultSourceLanguage: "en"}))
			exec := func(q string, args ...any) {
				_, err := s.db.ExecContext(ctx, q, args...)
				require.NoError(t, err)
			}
			require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
				return tx.StoreBlocksForItem(ctx, pid, stream, "old.json", []*model.Block{model.NewBlock("b1", "Hello")})
			}))
			for _, r := range [][4]string{
				{stream, "old.json", "hello", "u-mover"},
				{stream, "new.json", "hello", "u-earlier"},
				{stream, "new.json", "kept", "u-earlier"},
				{"elsewhere", "old.json", "hello", "u-elsewhere"},
			} {
				exec(`INSERT INTO edition_writers (project_id, stream, item_name, unit, variant, revision, author, origin, written_at)
					VALUES ($1,$2,$3,$4,'fr','r1',$5,'apply',NOW())`, pid, r[0], r[1], r[2], r[3])
			}
			require.NoError(t, s.HoldPendingCarries(ctx, []platstore.PendingCarry{
				{ProjectID: pid, Overlay: "o", ItemName: "old.json", Unit: "hello", Variant: "fr", ReviewedBy: "u-mover"},
				{ProjectID: pid, Overlay: "o", ItemName: "new.json", Unit: "hello", Variant: "fr", ReviewedBy: "u-earlier"},
			}))
			for _, r := range [][2]string{{"old.json", "k1"}, {"old.json", "k2"}, {"new.json", "k1"}} {
				exec(`INSERT INTO extraction_scanned_blocks (project_id, item_name, settings, block_key) VALUES ($1,$2,'s',$3)`, pid, r[0], r[1])
			}
			exec(`INSERT INTO assets (id, project_id, stream, item_name, blob_key, mime_type, filename, size_bytes) VALUES ('a1',$1,$2,'old.json','blob','image/png','a.png',1)`, pid, stream)

			var itemID string
			require.NoError(t, s.db.QueryRowContext(ctx,
				`SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name='old.json'`, pid, stream).Scan(&itemID))
			require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
				return tx.RenameItem(ctx, pid, stream, itemID, "new.json")
			}))

			list := func(q string, args ...any) []string {
				rows, err := s.db.QueryContext(ctx, q, args...)
				require.NoError(t, err)
				defer rows.Close()
				var out []string
				for rows.Next() {
					var v string
					require.NoError(t, rows.Scan(&v))
					out = append(out, v)
				}
				require.NoError(t, rows.Err())
				return out
			}
			assert.Equal(t, []string{"new.json hello u-mover", "new.json kept u-earlier"}, list(
				`SELECT item_name||' '||unit||' '||author FROM edition_writers WHERE project_id=$1 AND stream=$2 ORDER BY 1`, pid, stream))
			assert.Equal(t, []string{"old.json hello"}, list(
				`SELECT item_name||' '||unit FROM edition_writers WHERE project_id=$1 AND stream='elsewhere'`, pid))
			assert.Equal(t, []string{"new.json"}, list(`SELECT item_name FROM assets WHERE project_id=$1`, pid))

			carries := list(`SELECT item_name||' '||reviewed_by FROM overlay_pending_carries WHERE project_id=$1 ORDER BY 1`, pid)
			scanned := list(`SELECT item_name||' '||block_key FROM extraction_scanned_blocks WHERE project_id=$1 ORDER BY 1`, pid)
			if onMain {
				assert.Equal(t, []string{"new.json u-mover"}, carries)
				assert.Equal(t, []string{"new.json k1", "new.json k2"}, scanned)
				return
			}
			assert.Equal(t, []string{"new.json u-earlier", "old.json u-mover"}, carries)
			assert.Equal(t, []string{"new.json k1", "old.json k1", "old.json k2"}, scanned)
		})
	}
}
