package store_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/store"
)

// TestConvergenceWork_Holds: a gate holds the items and language it refused
// with its reason. Held work starts no run and a run's clear keeps it. A
// release returns the stream's rows held for one reason to needs_work, unread,
// once; a mark returns one held row; a row that needs a person is not held.
// Streams come back main first, then newest mark first.
func TestConvergenceWork_Holds(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			be.newProject(t, "proj-2")
			rs := store.NewConvergenceRunStore(be.db)
			held := func(project, stream string) map[string][][2]string {
				t.Helper()
				w, err := rs.HeldWork(ctx, project, stream)
				require.NoError(t, err)
				return w
			}
			unread := func(project string) []string {
				t.Helper()
				s, err := unreadStreams(ctx, rs, project)
				require.NoError(t, err)
				return s
			}

			// A push marks a.json; the run reads it and its production is
			// refused on credits for a.json and b.json in French.
			holdReason := func(project, stream string) string {
				t.Helper()
				r, err := rs.StreamHoldReason(ctx, project, stream)
				require.NoError(t, err)
				return r
			}
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "a.json", Kind: store.WorkDraft, Source: true}}))
			readWork(t, rs, "proj-1", "main")
			assert.Empty(t, holdReason("proj-1", "main"), "a stream that holds nothing has no hold reason")
			require.NoError(t, rs.HoldWork(ctx, "proj-1", "main", "fr", []string{"a.json", "b.json"}, "needs_credits"))
			assert.Equal(t, map[string][][2]string{"needs_credits": {{"a.json", "fr"}, {"b.json", "fr"}}}, held("proj-1", "main"))
			assert.Equal(t, "needs_credits", holdReason("proj-1", "main"))
			assert.Empty(t, holdReason("proj-2", "main"), "another project's hold is its own")
			assert.Empty(t, unread("proj-1"), "held work starts no run")
			clearRead(t, rs, "proj-1", "main")
			assert.Len(t, held("proj-1", "main")["needs_credits"], 2, "a run's clear keeps held work")
			awaiting, err := projectsWithWork(ctx, rs)
			require.NoError(t, err)
			assert.NotContains(t, awaiting, "proj-1")

			// A row that needs a person stays as it is.
			for range store.MaxDraftAttempts {
				_, err := rs.RecordDraftAttempt(ctx, "proj-1", "main", "c.json", "fr", 0, true)
				require.NoError(t, err)
			}
			require.NoError(t, rs.HoldWork(ctx, "proj-1", "main", "fr", []string{"c.json"}, "needs_credits"))
			np, err := rs.NeedsPerson(ctx, "proj-1", "main")
			require.NoError(t, err)
			assert.True(t, np["fr"]["c.json"], "a gate does not hold a person's work")

			// Another project's branch and main hold on the outage, later.
			require.NoError(t, rs.HoldWork(ctx, "proj-2", "feature", "fr", []string{"a.json"}, "ai_unavailable"))
			require.NoError(t, rs.HoldWork(ctx, "proj-2", "main", "fr", []string{"a.json"}, "ai_unavailable"))
			streams, err := rs.HeldStreams(ctx, []string{"ai_unavailable", "needs_credits"}, 0)
			require.NoError(t, err)
			assert.Equal(t, []store.HeldStream{
				{ProjectID: "proj-2", Stream: "main", Reason: "ai_unavailable"},
				{ProjectID: "proj-1", Stream: "main", Reason: "needs_credits"},
				{ProjectID: "proj-2", Stream: "feature", Reason: "ai_unavailable"},
			}, streams, "main first, then the newest mark")
			streams, err = rs.HeldStreams(ctx, []string{"quota_exceeded"}, 0)
			require.NoError(t, err)
			assert.Empty(t, streams)

			// A mark on a held row returns it to needs_work.
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "b.json", Locale: "fr", Kind: store.WorkCheck}}))
			assert.Equal(t, [][2]string{{"a.json", "fr"}}, held("proj-1", "main")["needs_credits"])
			assert.Equal(t, []string{"main"}, unread("proj-1"))
			readWork(t, rs, "proj-1", "main")

			// A release for another reason moves nothing; the right one moves
			// the rows once, unread.
			n, err := rs.ReleaseHeld(ctx, "proj-1", "main", "quota_exceeded")
			require.NoError(t, err)
			assert.Zero(t, n)
			n, err = rs.ReleaseHeld(ctx, "proj-1", "main", "needs_credits", "quota_exceeded")
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			n, err = rs.ReleaseHeld(ctx, "proj-1", "main", "needs_credits")
			require.NoError(t, err)
			assert.Zero(t, n, "a stream is released once")
			assert.Empty(t, held("proj-1", "main"))
			assert.Equal(t, []string{"main"}, unread("proj-1"), "released work is unread")

			// Held items whose drafts are queued after all go back to
			// needs_work as read as they were, and a run's clear deletes them.
			readWork(t, rs, "proj-1", "main")
			require.NoError(t, rs.HoldWork(ctx, "proj-1", "main", "fr", []string{"a.json"}, "quota_exceeded"))
			require.NoError(t, rs.ReleaseHeldItems(ctx, "proj-1", "main", "fr", []string{"a.json", "z.json"}))
			assert.Empty(t, held("proj-1", "main"))
			assert.Empty(t, unread("proj-1"))
			clearRead(t, rs, "proj-1", "main")
			scope, err := rs.ReadDraftScope(ctx, "proj-1", "main", "a.json", "fr")
			require.NoError(t, err)
			assert.Equal(t, store.DraftScope{State: store.WorkNeedsWork}, scope, "the row is gone")
		})
	}
}

func TestConvergenceWork_ReleaseAndOpenRun(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := t.Context()
			be.newProject(t, "proj")
			rs := store.NewConvergenceRunStore(be.db)
			run := &store.ConvergenceRun{ProjectID: "proj", Trigger: "hold_released"}
			require.NoError(t, rs.HoldWork(ctx, "proj", "main", "fr", []string{"a.json"}, "ai_unavailable"))
			require.NoError(t, rs.HoldWork(ctx, "proj", "main", "fr", []string{"b.json"}, "needs_credits"))

			n, opened, err := rs.ReleaseHeldAndOpenRun(ctx, run, "quota_exceeded")
			require.NoError(t, err)
			assert.Zero(t, n)
			assert.False(t, opened)
			active, err := rs.ActiveRun(ctx, "proj", "main")
			require.NoError(t, err)
			assert.Nil(t, active, "no matching work means no run")

			// Reusing a closed run's ID must fail and roll back the release.
			closed := &store.ConvergenceRun{ProjectID: "proj", State: store.ConvergenceRunParked, Trigger: "push"}
			require.NoError(t, rs.CreateRun(ctx, closed))
			run.ID = closed.ID
			_, _, err = rs.ReleaseHeldAndOpenRun(ctx, run, "ai_unavailable")
			require.Error(t, err)
			held, err := rs.HeldWork(ctx, "proj", "main")
			require.NoError(t, err)
			assert.Len(t, held["ai_unavailable"], 1)
			assert.Len(t, held["needs_credits"], 1)

			run.ID = ""
			n, opened, err = rs.ReleaseHeldAndOpenRun(ctx, run, "ai_unavailable")
			require.NoError(t, err)
			require.True(t, opened)
			assert.Equal(t, 1, n)
			assert.Equal(t, "main", run.Stream)
			assert.NotEmpty(t, run.ID)
			unread, err := rs.HasUnreadWork(ctx, "proj", "main")
			require.NoError(t, err)
			assert.True(t, unread)

			// The second reason joins the open run without replacing its trigger.
			other := &store.ConvergenceRun{ProjectID: "proj", Stream: "main", Trigger: "other"}
			n, opened, err = rs.ReleaseHeldAndOpenRun(ctx, other, "needs_credits")
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			assert.False(t, opened)
			assert.Empty(t, other.ID)
			active, err = rs.ActiveRun(ctx, "proj", "main")
			require.NoError(t, err)
			require.NotNil(t, active)
			assert.Equal(t, run.ID, active.ID)
			assert.Equal(t, "hold_released", active.Trigger)
			held, err = rs.HeldWork(ctx, "proj", "main")
			require.NoError(t, err)
			assert.Empty(t, held)
		})
	}
}

// Stopped work is what is held and what is left to a person, by project, stream
// and reason, with the first items of each. Work a run takes up is not in it.
func TestConvergenceWork_Stopped(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			be.newProject(t, "proj-2")
			be.newProject(t, "proj-3")
			rs := store.NewConvergenceRunStore(be.db)
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "owed.json", Locale: "fr", Kind: store.WorkDraft}}))
			require.NoError(t, rs.HoldWork(ctx, "proj-1", "main", "fr", []string{"c.json", "a.json", "b.json"}, "needs_credits"))
			require.NoError(t, rs.HoldWork(ctx, "proj-1", "main", "de", []string{"b.json"}, "needs_credits"))
			require.NoError(t, rs.HoldWork(ctx, "proj-1", "feature", "fr", []string{"a.json"}, "needs_credits"))
			require.NoError(t, rs.HoldWork(ctx, "proj-3", "main", "fr", []string{"a.json"}, "needs_ai_key"))
			for range store.MaxDraftAttempts {
				_, err := rs.RecordDraftAttempt(ctx, "proj-2", "main", "a.json", "de", 0, true)
				require.NoError(t, err)
			}

			got, err := rs.StoppedWork(ctx, []string{"proj-1", "proj-2"}, 2)
			require.NoError(t, err)
			assert.Equal(t, []store.StoppedWork{
				{ProjectID: "proj-1", Stream: "main", Reason: "needs_credits", Rows: [][2]string{{"a.json", "fr"}, {"b.json", "de"}, {"b.json", "fr"}}, Items: 3},
				{ProjectID: "proj-1", Stream: "feature", Reason: "needs_credits", Rows: [][2]string{{"a.json", "fr"}}, Items: 1},
				{ProjectID: "proj-2", Stream: "main", Rows: [][2]string{{"a.json", "de"}}, Items: 1},
			}, got)
			got, err = rs.StoppedWork(ctx, nil, 2)
			require.NoError(t, err)
			assert.Empty(t, got, "no project named is no project")
		})
	}
}
