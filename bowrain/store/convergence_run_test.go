package store_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// projectMaker creates the FK-parent project a run references, on the backend
// under test.
type convergeBackend struct {
	name       string
	db         *sql.DB
	newProject func(t *testing.T, id string)
}

// sqliteConvergeBackend builds a SQLite-backed store + project maker. SQLite is
// always exercised (no container needed).
func sqliteConvergeBackend(t *testing.T) convergeBackend {
	t.Helper()
	s, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "runs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return convergeBackend{
		name: "sqlite",
		db:   s.DB(),
		newProject: func(t *testing.T, id string) {
			require.NoError(t, s.CreateProject(t.Context(), &platstore.Project{ID: id, Name: id}))
		},
	}
}

// pgConvergeBackend builds a PostgreSQL-backed store + project maker. Skipped in
// -short mode by pgtest.NewTestDB.
func pgConvergeBackend(t *testing.T) convergeBackend {
	t.Helper()
	db := pgtest.NewTestDB(t)
	s, err := store.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	return convergeBackend{
		name: "postgres",
		db:   db.DB,
		newProject: func(t *testing.T, id string) {
			require.NoError(t, s.CreateProject(t.Context(), &platstore.Project{ID: id, Name: id}))
		},
	}
}

func TestConvergenceRunStore_Lifecycle(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)

			run := &store.ConvergenceRun{ProjectID: "proj-1", Trigger: "cli"}
			require.NoError(t, rs.CreateRun(ctx, run))
			assert.NotEmpty(t, run.ID)
			assert.Equal(t, store.ConvergenceRunRunning, run.State)

			// ActiveRun finds the running run.
			active, err := rs.ActiveRun(ctx, "proj-1", "main")
			require.NoError(t, err)
			require.NotNil(t, active)
			assert.Equal(t, run.ID, active.ID)

			// Update to converged with standing.
			run.State = store.ConvergenceRunConverged
			run.Passes = 2
			run.Standing = []store.ConvergenceLocaleStanding{
				{Locale: "fr-FR", State: "shippable", Units: 96, Produced: 96, ViaAI: 60, ViaMemory: 36},
				{Locale: "de-DE", State: "parked", Units: 96, Produced: 40},
			}
			now := run.CreatedAt
			run.FinishedAt = &now
			require.NoError(t, rs.UpdateRun(ctx, run))

			got, err := rs.GetRun(ctx, run.ID)
			require.NoError(t, err)
			assert.Equal(t, store.ConvergenceRunConverged, got.State)
			assert.Equal(t, 2, got.Passes)
			require.Len(t, got.Standing, 2)
			assert.Equal(t, "fr-FR", got.Standing[0].Locale)
			assert.Equal(t, 60, got.Standing[0].ViaAI)
			require.NotNil(t, got.FinishedAt)

			// No longer active.
			active, err = rs.ActiveRun(ctx, "proj-1", "main")
			require.NoError(t, err)
			assert.Nil(t, active)

			// List newest-first.
			runs, err := rs.ListRuns(ctx, "proj-1", 10)
			require.NoError(t, err)
			require.Len(t, runs, 1)
		})
	}
}

func TestConvergenceRunStore_Events(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			run := &store.ConvergenceRun{ProjectID: "proj-1", Trigger: "push"}
			require.NoError(t, rs.CreateRun(ctx, run))

			payloads := [][]byte{
				[]byte(`{"type":"pass_start","pass":1}`),
				[]byte(`{"type":"locale_done","locale":"fr-FR","done":10}`),
				[]byte(`{"type":"done","state":"converged"}`),
			}
			for i, p := range payloads {
				seq, err := rs.AppendEvent(ctx, run.ID, p)
				require.NoError(t, err)
				assert.Equal(t, i, seq)
			}

			// Replay from 0.
			seqs, got, err := rs.ListEvents(ctx, run.ID, 0)
			require.NoError(t, err)
			require.Len(t, got, 3)
			assert.Equal(t, []int{0, 1, 2}, seqs)
			assert.JSONEq(t, `{"type":"done","state":"converged"}`, string(got[2]))

			// Replay from a cursor.
			_, tail, err := rs.ListEvents(ctx, run.ID, 2)
			require.NoError(t, err)
			require.Len(t, tail, 1)
		})
	}
}

// TestConvergenceRunStore_HasRunBefore covers the cold-start probe behind the
// `first_run` analytics marker: a workspace's FIRST run must answer false, its
// second true, asked at start AND at terminal state, when later runs exist.
func TestConvergenceRunStore_HasRunBefore(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			rs := store.NewConvergenceRunStore(be.db)
			base := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

			// No projects at all → nothing ran (the empty-workspace boundary).
			had, err := rs.HasRunBefore(ctx, nil, base, "")
			require.NoError(t, err)
			assert.False(t, had)

			// A workspace with projects but no runs → nothing ran.
			be.newProject(t, "ws-proj-a")
			be.newProject(t, "ws-proj-b")
			be.newProject(t, "other-proj")
			ws := []string{"ws-proj-a", "ws-proj-b"}
			had, err = rs.HasRunBefore(ctx, ws, base, "")
			require.NoError(t, err)
			assert.False(t, had)

			// The workspace's FIRST run: excluding itself, nothing precedes it.
			first := &store.ConvergenceRun{ProjectID: "ws-proj-a", Trigger: "manual", CreatedAt: base}
			require.NoError(t, rs.CreateRun(ctx, first))
			had, err = rs.HasRunBefore(ctx, ws, first.CreatedAt, first.ID)
			require.NoError(t, err)
			assert.False(t, had, "the workspace's first run must read as first")

			// A second run, on the workspace's OTHER project, is not first.
			second := &store.ConvergenceRun{
				ProjectID: "ws-proj-b", Trigger: "push", CreatedAt: base.Add(time.Hour),
			}
			require.NoError(t, rs.CreateRun(ctx, second))
			had, err = rs.HasRunBefore(ctx, ws, second.CreatedAt, second.ID)
			require.NoError(t, err)
			assert.True(t, had, "a later run in the same workspace is not first")

			// The first run's answer is STABLE once a later run exists: the
			// completed event asks the same question minutes later.
			had, err = rs.HasRunBefore(ctx, ws, first.CreatedAt, first.ID)
			require.NoError(t, err)
			assert.False(t, had, "a later run must not retroactively unmark the first")

			// Another workspace's runs never count.
			had, err = rs.HasRunBefore(ctx, []string{"other-proj"}, base.Add(2*time.Hour), "")
			require.NoError(t, err)
			assert.False(t, had)
		})
	}
}

func TestConvergenceRunStore_LatestRunForProjects(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			rs := store.NewConvergenceRunStore(be.db)

			// No projects → nil, nil (the empty-workspace boundary).
			run, err := rs.LatestRunForProjects(ctx, nil)
			require.NoError(t, err)
			assert.Nil(t, run)

			// Projects without any runs → nil, nil.
			be.newProject(t, "proj-a")
			be.newProject(t, "proj-b")
			be.newProject(t, "proj-c") // never runs
			run, err = rs.LatestRunForProjects(ctx, []string{"proj-a", "proj-b", "proj-c"})
			require.NoError(t, err)
			assert.Nil(t, run)

			// Runs across projects → the newest run wins, regardless of project.
			base := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
			older := &store.ConvergenceRun{
				ProjectID: "proj-a", Trigger: "push",
				State: store.ConvergenceRunConverged, CreatedAt: base,
			}
			require.NoError(t, rs.CreateRun(ctx, older))
			newest := &store.ConvergenceRun{
				ProjectID: "proj-b", Trigger: "manual",
				State: store.ConvergenceRunParked, StallReason: convergence.StallNoProgress,
				CreatedAt: base.Add(time.Hour),
			}
			require.NoError(t, rs.CreateRun(ctx, newest))

			got, err := rs.LatestRunForProjects(ctx, []string{"proj-a", "proj-b", "proj-c"})
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, newest.ID, got.ID)
			assert.Equal(t, "proj-b", got.ProjectID)
			assert.Equal(t, store.ConvergenceRunParked, got.State)
			assert.Equal(t, convergence.StallNoProgress, got.StallReason)

			// Scoping: a filter that excludes the newest run's project falls
			// back to the newest run among the included projects.
			got, err = rs.LatestRunForProjects(ctx, []string{"proj-a", "proj-c"})
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, older.ID, got.ID)
		})
	}
}

// A run that read a push and then lost its process was failed with its derive
// unfinished. Failing it, by the sweep or at shutdown, counts the pushes it
// read as unread again, so a follow-up run derives them. A run that ended on
// its own keeps its reads.
// TestConvergenceRunStore_OneRunPerStream: the guard holds one running run per
// project and stream. A run on a branch leaves main free, a second run on the
// same stream is refused, and a run that names no stream is a run on main.
func TestConvergenceRunStore_OneRunPerStream(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)

			branch := &store.ConvergenceRun{ProjectID: "proj-1", Stream: "feature", Trigger: "push"}
			require.NoError(t, rs.CreateRunGuarded(ctx, branch))

			main := &store.ConvergenceRun{ProjectID: "proj-1", Trigger: "push"}
			require.NoError(t, rs.CreateRunGuarded(ctx, main), "a branch run leaves main free")
			assert.Equal(t, "main", main.Stream, "a run that names no stream runs on main")

			again := &store.ConvergenceRun{ProjectID: "proj-1", Stream: "main", Trigger: "cli"}
			require.ErrorIs(t, rs.CreateRunGuarded(ctx, again), store.ErrActiveRunExists)

			got, err := rs.ActiveRun(ctx, "proj-1", "feature")
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, branch.ID, got.ID)
			got, err = rs.ActiveRun(ctx, "proj-1", "")
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, main.ID, got.ID)
			got, err = rs.ActiveRun(ctx, "proj-1", "other")
			require.NoError(t, err)
			assert.Nil(t, got)
		})
	}
}

// TestConvergenceWork_AMarkAfterTheReadOutlivesTheRun: a run clears only the
// rows it read unchanged. A mark that lands after the read bumps the row's
// generation, so the row stays and the stream is worked again; a draft mark
// is not weakened by a later check mark.
func TestConvergenceWork_AMarkAfterTheReadOutlivesTheRun(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			kindOf := func(item string) string {
				t.Helper()
				var kind string
				require.NoError(t, be.db.QueryRowContext(ctx,
					`SELECT kind FROM convergence_work WHERE project_id = $1 AND item = $2`, "proj-1", item).Scan(&kind))
				return kind
			}

			require.NoError(t, rs.MarkWork(ctx, "proj-1", "", []store.WorkMark{
				{Item: "a.json"}, {Item: "b.json", Kind: store.WorkCheck},
			}))
			streams, err := unreadStreams(ctx, rs, "proj-1")
			require.NoError(t, err)
			assert.Equal(t, []string{"main"}, streams, "a mark that names no stream is on main")

			read, more, err := rs.ReadWork(ctx, "proj-1", "main", 10)
			require.NoError(t, err)
			assert.False(t, more)
			require.Len(t, read, 2, "the derive reads both rows")
			assert.Equal(t, "a.json", read[0].Item)
			assert.Equal(t, store.WorkNeedsWork, read[0].State)
			streams, err = unreadStreams(ctx, rs, "proj-1")
			require.NoError(t, err)
			assert.Empty(t, streams, "the derive read every mark")

			// While the run works, a push changes a.json again and a review
			// marks it for a check.
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "a.json", Kind: store.WorkCheck}}))
			assert.Equal(t, store.WorkDraft, kindOf("a.json"), "a check mark does not weaken a draft mark")

			cleared, err := rs.ClearWork(ctx, "proj-1", "main", read)
			require.NoError(t, err)
			assert.Len(t, cleared, 1, "only the row no mark changed since the read is cleared")
			streams, err = unreadStreams(ctx, rs, "proj-1")
			require.NoError(t, err)
			assert.Equal(t, []string{"main"}, streams, "the mark after the read waits for the next view")
			var left []string
			rows, err := be.db.QueryContext(ctx, `SELECT item FROM convergence_work WHERE project_id = $1 ORDER BY item`, "proj-1")
			require.NoError(t, err)
			for rows.Next() {
				var item string
				require.NoError(t, rows.Scan(&item))
				left = append(left, item)
			}
			require.NoError(t, rows.Close())
			assert.Equal(t, []string{"a.json"}, left, "the row read unchanged is cleared")

			// The next view reads and clears it.
			read, _, err = rs.ReadWork(ctx, "proj-1", "main", 10)
			require.NoError(t, err)
			_, err = rs.ClearWork(ctx, "proj-1", "main", read)
			require.NoError(t, err)
			streams, err = unreadStreams(ctx, rs, "proj-1")
			require.NoError(t, err)
			assert.Empty(t, streams)
		})
	}
}
