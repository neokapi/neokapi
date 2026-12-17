package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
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
				{ProjectID: pid, Overlay: "o", ItemName: "new.json", Unit: "kept", Variant: "fr", ReviewedBy: "u-earlier"},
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
				assert.Equal(t, []string{"new.json u-earlier", "new.json u-mover"}, carries)
				assert.Equal(t, []string{"new.json k1", "new.json k2"}, scanned)
				return
			}
			assert.Equal(t, []string{"new.json u-earlier", "old.json u-mover"}, carries)
			assert.Equal(t, []string{"new.json k1", "old.json k1", "old.json k2"}, scanned)
		})
	}
}

// Two decisions waiting on the same translation, one at each path of a move,
// are both a reviewer's verdict. The later one stands whichever path it is
// at, and of two given at once the one that does not approve. A pass that had
// claimed either finds that it no longer stands.
func TestRenameKeepsTheLaterPendingDecision(t *testing.T) {
	early := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)
	approve, reject := venue.ReviewStateApproved, venue.ReviewStateRejected
	for name, tc := range map[string]struct {
		moving, waiting     string
		movingAt, waitingAt time.Time
		want                string
	}{
		"an earlier approval moves onto a later rejection": {approve, reject, early, late, reject},
		"a later approval moves onto an earlier rejection": {approve, reject, late, early, approve},
		"a later rejection moves onto an earlier approval": {reject, approve, late, early, reject},
		"an earlier rejection moves onto a later approval": {reject, approve, early, late, approve},
		"an approval moves onto a rejection, at once":      {approve, reject, early, early, reject},
		"a rejection moves onto an approval, at once":      {reject, approve, early, early, reject},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s := newTestStore(t)
			const pid = "rename-pending"
			require.NoError(t, s.CreateProject(ctx, &platstore.Project{ID: pid, Name: "Rename", DefaultSourceLanguage: "en"}))
			require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
				return tx.StoreBlocksForItem(ctx, pid, "main", "old.json", []*model.Block{model.NewBlock("b1", "Hello")})
			}))
			at := func(item, state string, at time.Time) platstore.PendingCarry {
				return platstore.PendingCarry{ProjectID: pid, Overlay: "pr/7", ItemName: item, Unit: "hello", Variant: "fr",
					ReviewState: state, ReviewedBy: "u-reviewer", ReviewedAt: at}
			}
			require.NoError(t, s.HoldPendingCarries(ctx, []platstore.PendingCarry{
				at("old.json", tc.moving, tc.movingAt), at("new.json", tc.waiting, tc.waitingAt),
			}))
			claimed, err := s.ClaimPendingCarries(ctx, pid, 10, time.Minute)
			require.NoError(t, err)
			require.Len(t, claimed, 2)
			standing, err := s.StandingPendingCarries(ctx, claimed)
			require.NoError(t, err)
			require.Len(t, standing, 2)

			var itemID string
			require.NoError(t, s.db.QueryRowContext(ctx,
				`SELECT id FROM items WHERE project_id=$1 AND name='old.json'`, pid).Scan(&itemID))
			require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
				return tx.RenameItem(ctx, pid, "main", itemID, "new.json")
			}))

			got, err := s.PendingCarries(ctx, pid, 10)
			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, "new.json", got[0].ItemName)
			assert.Equal(t, tc.want, got[0].ReviewState)
			standing, err = s.StandingPendingCarries(ctx, claimed)
			require.NoError(t, err)
			for _, c := range standing {
				assert.Equal(t, tc.want, c.ReviewState, "a dropped decision no longer stands")
			}
			for _, c := range claimed {
				if c.ReviewState != tc.want {
					require.NoError(t, s.SettlePendingCarries(ctx, []platstore.PendingCarry{c}))
				}
			}
			got, err = s.PendingCarries(ctx, pid, 10)
			require.NoError(t, err)
			assert.Len(t, got, 1, "settling the dropped decision leaves the one that stands")
		})
	}
}

// A rename never lands on a file that holds content, so no order of renames
// merges the records of two files.
func TestRenameOntoAFileWithContentChangesNothing(t *testing.T) {
	ctx := t.Context()
	s := newTestStore(t)
	const pid = "rename-occupied"
	require.NoError(t, s.CreateProject(ctx, &platstore.Project{ID: pid, Name: "Rename", DefaultSourceLanguage: "en"}))
	for _, name := range []string{"a.json", "b.json"} {
		require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
			return tx.StoreBlocksForItem(ctx, pid, "main", name, []*model.Block{model.NewBlock(name, "Text of "+name)})
		}))
		_, err := s.db.ExecContext(ctx, `INSERT INTO edition_writers (project_id, stream, item_name, unit, variant, revision, author, origin, written_at)
			VALUES ($1,'main',$2,'hello','fr','r1',$3,'apply',$4)`, pid, name, "writer of "+name, time.Now())
		require.NoError(t, err)
	}
	var itemID string
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT id FROM items WHERE project_id=$1 AND name='a.json'`, pid).Scan(&itemID))
	err := s.ApplyPush(ctx, func(tx platstore.PushApplier) error { return tx.RenameItem(ctx, pid, "main", itemID, "b.json") })
	require.ErrorContains(t, err, "still holds content there")
	writers, err := s.EditionWriters(ctx, pid, "main", []string{"a.json", "b.json"})
	require.NoError(t, err)
	require.Len(t, writers, 2)
	for _, w := range writers {
		assert.Equal(t, "writer of "+w.ItemName, w.Author)
	}
}

// A decision recorded while a push applies waits for it, so the ledger the
// push judged its records against is the one it writes to.
func TestADecisionWaitsForAPushThatReadTheLedger(t *testing.T) {
	ctx := t.Context()
	s := newTestStore(t)
	const pid = "decision-waits"
	require.NoError(t, s.CreateProject(ctx, &platstore.Project{ID: pid, Name: "Waits", DefaultSourceLanguage: "en"}))
	decided := make(chan error, 1)
	require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		if _, err := tx.ListUnitDecisions(ctx, pid, "main"); err != nil {
			return err
		}
		go func() {
			_, err := s.UpsertUnitDecisions(ctx, pid, "main", []venue.UnitDecision{{
				ItemName: "a.json", Unit: "hello", Variant: "fr", Status: string(model.TargetStatusEstablished),
				ReviewState: venue.ReviewStateApproved, Updated: "2026-12-01T10:00:00Z"}})
			decided <- err
		}()
		require.Eventually(t, func() bool {
			var waiting bool
			err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_database d ON d.oid=l.database
				WHERE d.datname=current_database() AND l.locktype='advisory' AND l.mode='ShareLock' AND NOT l.granted)`).Scan(&waiting)
			return err == nil && waiting
		}, 10*time.Second, 10*time.Millisecond, "the decision waits for the push")
		held, err := tx.ListUnitDecisions(ctx, pid, "main")
		assert.Empty(t, held)
		return err
	}))
	require.NoError(t, <-decided)
	held, err := s.ListUnitDecisions(ctx, pid, "main")
	require.NoError(t, err)
	assert.Len(t, held, 1)
}
