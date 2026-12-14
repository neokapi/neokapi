package store_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/store"
)

// TestConvergenceWork_DraftAttempts: drafts that leave an item and language
// owing work count against the source they were made from, and the one that
// reaches MaxDraftAttempts moves the row to needs_person. A draft that
// answers the item resets the count, a draft made against a source that has
// since changed is not counted, and a source mark returns the row to
// needs_work. A run's clear keeps the rows that count drafts.
func TestConvergenceWork_DraftAttempts(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			scope := func() store.DraftScope {
				t.Helper()
				d, err := rs.ReadDraftScope(ctx, "proj-1", "main", "a.json", "fr")
				require.NoError(t, err)
				return d
			}
			attempt := func(gen int64, stillOwed bool) string {
				t.Helper()
				state, err := rs.RecordDraftAttempt(ctx, "proj-1", "main", "a.json", "fr", gen, stillOwed)
				require.NoError(t, err)
				return state
			}

			assert.Equal(t, store.DraftScope{State: store.WorkNeedsWork}, scope(), "no row reads as needs_work")

			// Two drafts leave work owed, and one answers the item.
			assert.Equal(t, store.WorkNeedsWork, attempt(0, true))
			assert.Equal(t, store.WorkNeedsWork, attempt(0, true))
			assert.Equal(t, 2, scope().Attempts)
			streams, err := unreadStreams(ctx, rs, "proj-1")
			require.NoError(t, err)
			assert.Empty(t, streams, "a draft is no mark")
			clearRead(t, rs, "proj-1", "main")
			assert.Equal(t, 2, scope().Attempts, "a run's clear keeps the count")
			attempt(0, false)
			assert.Equal(t, 0, scope().Attempts)

			// Three in a row need a person.
			attempt(0, true)
			attempt(0, true)
			assert.Equal(t, store.WorkNeedsPerson, attempt(0, true))
			assert.Equal(t, store.DraftScope{State: store.WorkNeedsPerson, Attempts: 3}, scope())
			assert.Empty(t, attempt(0, true), "a row that needs a person counts nothing more")
			clearRead(t, rs, "proj-1", "main")
			left, err := rs.NeedsPerson(ctx, "proj-1", "main")
			require.NoError(t, err)
			assert.Equal(t, map[string]map[string]bool{"fr": {"a.json": true}}, left, "a run's clear keeps it")

			// A mark that is not a source change leaves it to the person.
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "a.json", Locale: "fr"}}))
			assert.Equal(t, store.WorkNeedsPerson, scope().State)

			// The item's source changes: the count starts over at a new
			// generation, and a draft made against the old one is not
			// counted.
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "a.json", Source: true}}))
			d := scope()
			assert.Equal(t, store.DraftScope{State: store.WorkNeedsWork, SourceGeneration: 1}, d)
			assert.Empty(t, attempt(0, true), "drafted against the source before the change")
			assert.Equal(t, store.WorkNeedsWork, attempt(1, true))
			assert.Equal(t, 1, scope().Attempts)

			// A person answers it: the row goes.
			attempt(1, true)
			attempt(1, true)
			require.NoError(t, rs.ResolveNeedsPerson(ctx, "proj-1", "main", "a.json", "fr"))
			left, err = rs.NeedsPerson(ctx, "proj-1", "main")
			require.NoError(t, err)
			assert.Empty(t, left)
		})
	}
}

// readWork reads the stream's needs-work rows, as a view's derive does.
func readWork(t *testing.T, rs *store.ConvergenceRunStore, project, stream string) []store.WorkRow {
	t.Helper()
	rows, _, err := rs.ReadWork(t.Context(), project, stream, 1000)
	require.NoError(t, err)
	return rows
}

// clearRead clears every row a view reads, as a view whose last derive found
// all of them current does.
func clearRead(t *testing.T, rs *store.ConvergenceRunStore, project, stream string) {
	t.Helper()
	_, err := rs.ClearWork(t.Context(), project, stream, readWork(t, rs, project, stream))
	require.NoError(t, err)
}
