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

// TestConvergenceWork_CheckFailed: a check mark whose recheck fails becomes a
// draft mark of the failing item and language, read and at the generation the
// view read, so the view that rechecked it clears it once it is current. The
// mark of every language stays a check mark, a held row is left held, and a
// source mark keeps the failure for the item's next draft.
func TestConvergenceWork_CheckFailed(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			scope := func(item, locale string) store.DraftScope {
				t.Helper()
				d, err := rs.ReadDraftScope(ctx, "proj-1", "main", item, locale)
				require.NoError(t, err)
				return d
			}

			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{
				{Item: "a.json", Kind: store.WorkCheck},
				{Item: "b.json", Locale: "fr", Kind: store.WorkCheck},
				{Item: "c.json", Locale: "fr", Kind: store.WorkCheck},
			}))
			require.NoError(t, rs.HoldWork(ctx, "proj-1", "main", "fr", []string{"c.json"}, "needs_credits"))
			read := readWork(t, rs, "proj-1", "main")
			require.Len(t, read, 2, "the held row waits")

			n, err := rs.MarkCheckFailed(ctx, "proj-1", "main", []store.WorkRow{
				{Item: "a.json", Locale: "fr"}, {Item: "b.json", Locale: "fr"}, {Item: "c.json", Locale: "fr"},
				{Item: "a.json"},
			})
			require.NoError(t, err)
			assert.Equal(t, 2, n, "the held row and a row of every language are not marked")
			assert.True(t, scope("a.json", "fr").CheckFailed)
			assert.True(t, scope("b.json", "fr").CheckFailed)
			assert.False(t, scope("c.json", "fr").CheckFailed)
			assert.False(t, scope("a.json", "de").CheckFailed)

			streams, err := unreadStreams(ctx, rs, "proj-1")
			require.NoError(t, err)
			assert.Empty(t, streams, "a failed recheck starts no view")
			n, err = rs.MarkCheckFailed(ctx, "proj-1", "main", []store.WorkRow{{Item: "b.json", Locale: "fr"}})
			require.NoError(t, err)
			assert.Zero(t, n, "marked once")

			kinds := map[string]string{}
			for _, r := range readWork(t, rs, "proj-1", "main") {
				kinds[r.Item+"|"+r.Locale] = r.Kind
			}
			assert.Equal(t, map[string]string{
				"a.json|": store.WorkCheck, "a.json|fr": store.WorkDraft, "b.json|fr": store.WorkDraft,
			}, kinds)

			// The view's read generation still clears b.json, the row it
			// rechecked and then drafted.
			cleared, err := rs.ClearWork(ctx, "proj-1", "main", read)
			require.NoError(t, err)
			assert.Len(t, cleared, 2)

			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "a.json", Source: true}}))
			assert.True(t, scope("a.json", "fr").CheckFailed, "a source change keeps the failure")
		})
	}
}

// TestConvergenceWork_ReadMarks: a read mark opens no view of its own, and the
// stream's next view derives it. It bumps the generation, so a view that read
// the row before does not clear it, and it leaves an unread mark unread.
func TestConvergenceWork_ReadMarks(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			unread := func() []string {
				t.Helper()
				streams, err := unreadStreams(ctx, rs, "proj-1")
				require.NoError(t, err)
				return streams
			}

			approval := store.WorkMark{Item: "a.json", Locale: "fr", Kind: store.WorkCheck, Read: true}
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{approval}))
			assert.Empty(t, unread(), "a read mark opens no view")
			read := readWork(t, rs, "proj-1", "main")
			require.Len(t, read, 1, "the next view derives it")

			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{approval}))
			assert.Empty(t, unread())
			cleared, err := rs.ClearWork(ctx, "proj-1", "main", read)
			require.NoError(t, err)
			assert.Empty(t, cleared, "marked again since the view read it")

			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "a.json", Locale: "fr"}}))
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{approval}))
			assert.Equal(t, []string{"main"}, unread(), "an unread mark stays unread")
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

// TestConvergenceWork_TryNeedsPersonAgain: trying again sends the asked
// needs_person rows back to needs_work with their attempts reset, and the
// next view reads them as marks. A language or items narrow what it asks,
// and rows in another state are left alone.
func TestConvergenceWork_TryNeedsPersonAgain(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			needsPerson := func(item, locale string) {
				t.Helper()
				for range store.MaxDraftAttempts {
					_, err := rs.RecordDraftAttempt(ctx, "proj-1", "main", item, locale, 0, true)
					require.NoError(t, err)
				}
			}
			needsPerson("a.json", "fr")
			needsPerson("b.json", "fr")
			needsPerson("a.json", "de")
			_, err := rs.RecordDraftAttempt(ctx, "proj-1", "main", "c.json", "fr", 0, true)
			require.NoError(t, err)

			got, err := rs.TryNeedsPersonAgain(ctx, "proj-1", "main", "fr", []string{"a.json"})
			require.NoError(t, err)
			assert.Equal(t, []store.WorkRow{{Item: "a.json", Locale: "fr", Kind: store.WorkDraft, State: store.WorkNeedsWork}}, got.Reopened)
			assert.Empty(t, got.Kept)
			scope, err := rs.ReadDraftScope(ctx, "proj-1", "main", "a.json", "fr")
			require.NoError(t, err)
			assert.Equal(t, store.WorkNeedsWork, scope.State)
			assert.Zero(t, scope.Attempts)
			marked := false
			for _, r := range readWork(t, rs, "proj-1", "main") {
				if r.Item == "a.json" && r.Locale == "fr" && r.State == store.WorkNeedsWork && r.Kind == store.WorkDraft {
					marked = true
				}
			}
			assert.True(t, marked, "the next view reads the row as a mark")

			got, err = rs.TryNeedsPersonAgain(ctx, "proj-1", "main", "", nil)
			require.NoError(t, err)
			assert.ElementsMatch(t, []store.WorkRow{
				{Item: "a.json", Locale: "de", Kind: store.WorkDraft, State: store.WorkNeedsWork},
				{Item: "b.json", Locale: "fr", Kind: store.WorkDraft, State: store.WorkNeedsWork},
			}, got.Reopened, "every language and item")
			left, err := rs.NeedsPerson(ctx, "proj-1", "main")
			require.NoError(t, err)
			assert.Empty(t, left)

			scope, err = rs.ReadDraftScope(ctx, "proj-1", "main", "c.json", "fr")
			require.NoError(t, err)
			assert.Equal(t, 1, scope.Attempts, "a row still being drafted is left alone")
		})
	}
}

func TestConvergenceWork_ReturnWorkUnread(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{
				{Item: "a.json", Kind: store.WorkDraft}, {Item: "b.json", Kind: store.WorkDraft},
			}))
			read, _, err := rs.ReadWork(ctx, "proj-1", "main", 100)
			require.NoError(t, err)
			require.Len(t, read, 2)
			unread, err := rs.HasUnreadWork(ctx, "proj-1", "main")
			require.NoError(t, err)
			require.False(t, unread)

			// b.json is marked again after the read: it is unread already, and
			// the return leaves its newer mark as it is.
			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "b.json", Kind: store.WorkDraft}}))
			n, err := rs.ReturnWorkUnread(ctx, "proj-1", "main", read)
			require.NoError(t, err)
			assert.Equal(t, 1, n, "a.json returns; b.json's newer mark is not the one read")

			again, _, err := rs.ReadWork(ctx, "proj-1", "main", 100)
			require.NoError(t, err)
			assert.Len(t, again, 2, "both rows stay owed")
		})
	}
}

// TestConvergenceWork_ListsADecisionOnce: a rule that is looked at again marks
// the same rows for the same decision, and the row names that decision once.
func TestConvergenceWork_ListsADecisionOnce(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := t.Context()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			for _, tc := range []struct {
				name string
				asks []string
				want string
			}{
				{"twice", []string{"DVJ98yHi", "DVJ98yHi"}, "DVJ98yHi"},
				{"another in between", []string{"DVJ98yHi", "k2", "DVJ98yHi"}, "DVJ98yHi,k2"},
				{"the beginning of another", []string{"DVJ98yHi", "DVJ", "98yHi", "DVJ"}, "DVJ98yHi,DVJ,98yHi"},
				{"several at once", []string{"a,b", "b,c,c", "", "c,a"}, "a,b,c"},
				{"none before", []string{"", "a"}, "a"},
				{"none", []string{"", ""}, ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					for _, asked := range tc.asks {
						require.NoError(t, rs.MarkWork(ctx, "proj-1", tc.name, []store.WorkMark{{Kind: store.WorkCheck, Decisions: asked}}))
					}
					rows, _, err := rs.ReadWork(ctx, "proj-1", tc.name, 10)
					require.NoError(t, err)
					require.Len(t, rows, 1)
					assert.Equal(t, tc.want, rows[0].Decisions)
					assert.Equal(t, int64(len(tc.asks)), rows[0].Generation, "each mark counts, so a run that read the row before does not clear it")
				})
			}
		})
	}
}
