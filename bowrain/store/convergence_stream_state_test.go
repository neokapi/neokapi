package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConvergenceStreams_State: a stream's state counts its needs-work rows
// by state and hold reason, reads its lease and languages, and names its
// newest view; streams list main first.
func TestConvergenceStreams_State(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			now := time.Now()

			// A stream nothing touched is empty.
			st, err := rs.StreamStateOf(ctx, "proj-1", "", now)
			require.NoError(t, err)
			assert.Equal(t, "main", st.Stream)
			assert.Zero(t, st.NeedsWork)
			assert.Nil(t, st.LatestRun)
			assert.False(t, st.Running())

			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{
				{Item: "a.json", Locale: "nb", Kind: store.WorkDraft},
				{Item: "b.json", Locale: "nb", Kind: store.WorkDraft},
				{Item: "c.json", Locale: "nb", Kind: store.WorkDraft},
				{Item: "d.json", Locale: "de", Kind: store.WorkDraft, Read: true},
			}))
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "feature", []store.WorkMark{
				{Item: "a.json", Locale: "nb", Kind: store.WorkCheck},
			}))
			require.NoError(t, rs.HoldWork(ctx, "proj-1", "main", "nb", []string{"a.json"}, "needs_credits"))
			_, err = be.db.ExecContext(ctx,
				`UPDATE convergence_work SET state = $1 WHERE project_id = $2 AND item = $3`,
				store.WorkNeedsPerson, "proj-1", "b.json")
			require.NoError(t, err)
			require.NoError(t, rs.SetStreamLanguages(ctx, "proj-1", "main", map[string]string{"nb": store.LanguageBehind, "de": store.LanguagePassed}))
			took, err := rs.TakeStream(ctx, "proj-1", "feature", "task-a", now.Add(time.Minute), now)
			require.NoError(t, err)
			require.True(t, took)

			older := &store.ConvergenceRun{ProjectID: "proj-1", Stream: "main", Trigger: "push", State: store.ConvergenceRunParked}
			older.CreatedAt = now.Add(-time.Hour)
			require.NoError(t, rs.CreateRun(ctx, older))
			newer := &store.ConvergenceRun{ProjectID: "proj-1", Stream: "main", Trigger: "cli", State: store.ConvergenceRunConverged}
			newer.CreatedAt = now.Add(-time.Minute)
			require.NoError(t, rs.CreateRun(ctx, newer))
			release := &store.ConvergenceRun{ProjectID: "proj-1", Stream: "release", Trigger: "manual", State: store.ConvergenceRunRunning}
			require.NoError(t, rs.CreateRun(ctx, release))

			all, err := rs.StreamStates(ctx, "proj-1", now)
			require.NoError(t, err)
			require.Len(t, all, 3)
			assert.Equal(t, []string{"main", "feature", "release"}, []string{all[0].Stream, all[1].Stream, all[2].Stream})

			main := all[0]
			assert.Equal(t, 2, main.NeedsWork, "c.json and d.json are owed")
			assert.Equal(t, 1, main.Unread, "d.json was read")
			assert.Equal(t, map[string]int{"needs_credits": 1}, main.Held)
			assert.Equal(t, 1, main.HeldCount())
			assert.Equal(t, 1, main.NeedsPerson)
			assert.False(t, main.Leased)
			assert.True(t, main.LastActiveAt.IsZero(), "no server has taken the stream")
			assert.Equal(t, map[string]string{"nb": store.LanguageBehind, "de": store.LanguagePassed}, main.Languages)
			require.NotNil(t, main.LatestRun)
			assert.Equal(t, newer.ID, main.LatestRun.ID)
			assert.False(t, main.Running())

			feature := all[1]
			assert.Equal(t, 1, feature.NeedsWork)
			assert.True(t, feature.Leased)
			assert.Equal(t, now.UTC(), feature.LastActiveAt)
			assert.True(t, feature.Running(), "a server holds the lease")
			assert.Nil(t, feature.LatestRun)

			assert.True(t, all[2].Running(), "its view is running")

			// A lease that expired is not held.
			later, err := rs.StreamStateOf(ctx, "proj-1", "feature", now.Add(2*time.Minute))
			require.NoError(t, err)
			assert.False(t, later.Leased)

			views, err := rs.ListStreamRuns(ctx, "proj-1", "", 10)
			require.NoError(t, err)
			require.Len(t, views, 2)
			assert.Equal(t, []string{newer.ID, older.ID}, []string{views[0].ID, views[1].ID})

			_, err = be.db.ExecContext(ctx,
				`UPDATE convergence_streams SET last_active_at = 'yesterday' WHERE project_id = $1 AND stream = $2`,
				"proj-1", "feature")
			require.NoError(t, err)
			all, err = rs.StreamStates(ctx, "proj-1", now)
			require.ErrorContains(t, err, "parse last_active_at")
			require.ErrorContains(t, err, "proj-1")
			require.ErrorContains(t, err, "feature")
			assert.Nil(t, all)
		})
	}
}
