package store_test

import (
	"context"
	"testing"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// unreadStreams returns the project's streams the reconciler would take for
// marked work now: needs_work rows no derive has read, on a project that
// converges on push.
func unreadStreams(ctx context.Context, rs *store.ConvergenceRunStore, projectID string) ([]string, error) {
	now := time.Now()
	all, err := rs.StreamsWithWork(ctx, now, now, now, 100)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range all {
		if c.ProjectID == projectID {
			out = append(out, c.Stream)
		}
	}
	return out, nil
}

// projectsWithWork returns the projects of every stream the reconciler would
// take now.
func projectsWithWork(ctx context.Context, rs *store.ConvergenceRunStore) ([]string, error) {
	now := time.Now()
	all, err := rs.StreamsWithWork(ctx, now, now, now, 100)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range all {
		out = append(out, c.ProjectID)
	}
	return out, nil
}

// TestConvergenceStreams_Leases: one owner holds a stream's lease at a time;
// it renews and gives it up, and an expired lease goes to the next taker.
func TestConvergenceStreams_Leases(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			now := time.Now()
			lease := 90 * time.Second

			took, err := rs.TakeStream(ctx, "proj-1", "", "task-a", now.Add(lease), now)
			require.NoError(t, err)
			assert.True(t, took, "a stream nobody holds is taken")
			took, err = rs.TakeStream(ctx, "proj-1", "main", "task-b", now.Add(lease), now)
			require.NoError(t, err)
			assert.False(t, took, "a held lease is not taken")
			took, err = rs.TakeStream(ctx, "proj-1", "main", "task-a", now.Add(lease), now)
			require.NoError(t, err)
			assert.True(t, took, "the holder takes its own lease again")
			took, err = rs.TakeStream(ctx, "proj-1", "feature", "task-b", now.Add(lease), now)
			require.NoError(t, err)
			assert.True(t, took, "another stream of the project is free")

			held, err := rs.RenewStream(ctx, "proj-1", "main", "task-a", now.Add(lease))
			require.NoError(t, err)
			assert.True(t, held)
			held, err = rs.RenewStream(ctx, "proj-1", "main", "task-b", now.Add(lease))
			require.NoError(t, err)
			assert.False(t, held, "only the holder renews")

			// task-a stops renewing; after the lease, task-b takes the stream
			// and task-a learns it on its next renewal.
			later := now.Add(2 * lease)
			took, err = rs.TakeStream(ctx, "proj-1", "main", "task-b", later.Add(lease), later)
			require.NoError(t, err)
			assert.True(t, took, "an expired lease is taken")
			held, err = rs.RenewStream(ctx, "proj-1", "main", "task-a", later.Add(lease))
			require.NoError(t, err)
			assert.False(t, held)

			// Given up, the stream is free at once.
			require.NoError(t, rs.ReleaseStream(ctx, "proj-1", "main", "task-a"), "a release by a former holder changes nothing")
			took, err = rs.TakeStream(ctx, "proj-1", "main", "task-c", later.Add(lease), later)
			require.NoError(t, err)
			assert.False(t, took)
			require.NoError(t, rs.ReleaseStream(ctx, "proj-1", "main", "task-b"))
			took, err = rs.TakeStream(ctx, "proj-1", "main", "task-c", later.Add(lease), later)
			require.NoError(t, err)
			assert.True(t, took)
		})
	}
}

// TestConvergenceStreams_WhatTheReconcilerTakes: marked work on an on-push
// project, and open views, are taken in order: main first, then streams with
// an open view, then the oldest mark. Held work, a person's work, work read by
// a derive, a manual project's marks, a leased stream and a view a server
// before stream leases still drives are left out.
func TestConvergenceStreams_WhatTheReconcilerTakes(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			for _, p := range []string{"a", "b", "c", "d", "e", "f", "g"} {
				be.newProject(t, p)
			}
			rs := store.NewConvergenceRunStore(be.db)
			mark := func(project, stream string) {
				t.Helper()
				require.NoError(t, rs.MarkWork(ctx, project, stream, []store.WorkMark{{Item: "x.json"}}))
			}
			// Oldest mark first among the branches: b's before a's.
			mark("b", "feature")
			mark("a", "feature")
			mark("c", "main")
			// d's branch has an open view and no mark: a converge-now.
			require.NoError(t, rs.CreateRunGuarded(ctx, &store.ConvergenceRun{ProjectID: "d", Stream: "feature", Trigger: "manual"}))
			// e's work is held, f's main was read by a derive.
			mark("e", "main")
			require.NoError(t, rs.HoldWork(ctx, "e", "main", "", []string{"x.json"}, "needs_credits"))
			mark("f", "main")
			require.NoError(t, rs.ReadWork(ctx, "f", "main"))

			now := time.Now()
			all, err := rs.StreamsWithWork(ctx, now, now.Add(-time.Hour), now.Add(-90*time.Second), 100)
			require.NoError(t, err)
			assert.Equal(t, []store.StreamCandidate{{ProjectID: "d", Stream: "feature", OpenView: true}}, all,
				"a fresh mark waits for the change that made it to open a view")

			all, err = rs.StreamsWithWork(ctx, now, now, now.Add(-90*time.Second), 100)
			require.NoError(t, err)
			assert.Equal(t, []store.StreamCandidate{
				{ProjectID: "c", Stream: "main"},
				{ProjectID: "d", Stream: "feature", OpenView: true},
				{ProjectID: "b", Stream: "feature"},
				{ProjectID: "a", Stream: "feature"},
			}, all)

			// A manual project's marks wait for a converge-now.
			_, err = be.db.ExecContext(ctx, `UPDATE projects SET converge_policy = $1 WHERE id = $2`, platstore.ConvergePolicyManual, "b")
			require.NoError(t, err)
			// A leased stream is someone's.
			took, err := rs.TakeStream(ctx, "c", "main", "task-a", now.Add(90*time.Second), now)
			require.NoError(t, err)
			require.True(t, took)
			// g's view is driven by a server that predates stream leases.
			_, err = be.db.ExecContext(ctx,
				`INSERT INTO convergence_runs (id, project_id, stream, trigger, state, created_at, owner, heartbeat_at)
				 VALUES ('legacy', 'g', 'main', 'push', 'running', $1, 'old-task', $1)`,
				now.UTC().Format("2006-01-02T15:04:05.000000000Z07:00"))
			require.NoError(t, err)

			all, err = rs.StreamsWithWork(ctx, now, now, now.Add(-90*time.Second), 100)
			require.NoError(t, err)
			assert.Equal(t, []store.StreamCandidate{
				{ProjectID: "d", Stream: "feature", OpenView: true},
				{ProjectID: "a", Stream: "feature"},
			}, all)

			// Once the old server stops renewing it, its view is adopted.
			all, err = rs.StreamsWithWork(ctx, now.Add(5*time.Minute), now, now.Add(3*time.Minute), 100)
			require.NoError(t, err)
			assert.Contains(t, all, store.StreamCandidate{ProjectID: "g", Stream: "main", OpenView: true})

			unread, err := rs.HasUnreadWork(ctx, "a", "feature")
			require.NoError(t, err)
			assert.True(t, unread)
			unread, err = rs.HasUnreadWork(ctx, "f", "main")
			require.NoError(t, err)
			assert.False(t, unread)
		})
	}
}

// TestConvergenceStreams_RenewView: a view's renewal reports whether it is
// still running, and a terminal state written elsewhere is final.
func TestConvergenceStreams_RenewView(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			view := &store.ConvergenceRun{ProjectID: "proj-1", Trigger: "manual", Locales: []string{"fr", "de"}}
			require.NoError(t, rs.CreateRunGuarded(ctx, view))
			got, err := rs.ActiveRun(ctx, "proj-1", "main")
			require.NoError(t, err)
			assert.Equal(t, []string{"fr", "de"}, got.Locales, "the languages a converge-now asked for")

			running, err := rs.RenewView(ctx, view.ID, time.Now())
			require.NoError(t, err)
			assert.True(t, running)

			// Another server cancels the view; the driver's later writes
			// leave the canceled row as it is.
			canceled := *view
			canceled.State = store.ConvergenceRunCanceled
			canceled.Error = "canceled"
			require.NoError(t, rs.UpdateRun(ctx, &canceled))
			view.Passes = 3
			view.State = store.ConvergenceRunConverged
			require.NoError(t, rs.UpdateRun(ctx, view))
			got, err = rs.GetRun(ctx, view.ID)
			require.NoError(t, err)
			assert.Equal(t, store.ConvergenceRunCanceled, got.State)
			assert.Equal(t, 0, got.Passes)

			running, err = rs.RenewView(ctx, view.ID, time.Now())
			require.NoError(t, err)
			assert.False(t, running, "the driver sees the cancel on its next renewal")
		})
	}
}
