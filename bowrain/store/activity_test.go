package store

import (
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestActivityStore(t *testing.T) *ActivityStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	_, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	return NewActivityStore(db.DB)
}

func TestActivityStore_CreateAndList(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()

	t.Run("create activity", func(t *testing.T) {
		a := &Activity{
			WorkspaceID: "ws-1",
			ProjectID:   "proj-1",
			ActorID:     "user-1",
			ActorName:   "Alice",
			Type:        ActivityProjectCreated,
			EntityType:  "project",
			EntityID:    "proj-1",
			Summary:     "created project Test",
			Data:        map[string]string{"name": "Test"},
		}
		err := store.Create(ctx, a)
		require.NoError(t, err)
		assert.NotEmpty(t, a.ID)
		assert.False(t, a.CreatedAt.IsZero())
	})

	t.Run("list returns activities", func(t *testing.T) {
		result, err := store.List(ctx, ActivityQuery{WorkspaceID: "ws-1"})
		require.NoError(t, err)
		assert.Len(t, result.Activities, 1)
		assert.Equal(t, ActivityProjectCreated, result.Activities[0].Type)
		assert.Equal(t, "Alice", result.Activities[0].ActorName)
		assert.Equal(t, "Test", result.Activities[0].Data["name"])
	})

	t.Run("filter by project", func(t *testing.T) {
		result, err := store.List(ctx, ActivityQuery{WorkspaceID: "ws-1", ProjectID: "proj-1"})
		require.NoError(t, err)
		assert.Len(t, result.Activities, 1)

		result, err = store.List(ctx, ActivityQuery{WorkspaceID: "ws-1", ProjectID: "nonexistent"})
		require.NoError(t, err)
		assert.Empty(t, result.Activities)
	})

	t.Run("filter by actor", func(t *testing.T) {
		result, err := store.List(ctx, ActivityQuery{WorkspaceID: "ws-1", ActorID: "user-1"})
		require.NoError(t, err)
		assert.Len(t, result.Activities, 1)

		result, err = store.List(ctx, ActivityQuery{WorkspaceID: "ws-1", ActorID: "user-other"})
		require.NoError(t, err)
		assert.Empty(t, result.Activities)
	})

	t.Run("filter by type prefix", func(t *testing.T) {
		result, err := store.List(ctx, ActivityQuery{WorkspaceID: "ws-1", Type: "project"})
		require.NoError(t, err)
		assert.Len(t, result.Activities, 1)

		result, err = store.List(ctx, ActivityQuery{WorkspaceID: "ws-1", Type: "block"})
		require.NoError(t, err)
		assert.Empty(t, result.Activities)
	})
}

func TestActivityStore_Pagination(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()

	// Create 5 activities with staggered timestamps.
	for i := range 5 {
		a := &Activity{
			WorkspaceID: "ws-1",
			ProjectID:   "proj-1",
			ActorID:     "user-1",
			Type:        ActivityBlockTranslated,
			Summary:     "translated block",
			CreatedAt:   time.Now().UTC().Add(time.Duration(-5+i) * time.Second),
		}
		require.NoError(t, store.Create(ctx, a))
	}

	// Page 1: 3 items.
	result, err := store.List(ctx, ActivityQuery{WorkspaceID: "ws-1", Limit: 3})
	require.NoError(t, err)
	assert.Len(t, result.Activities, 3)
	assert.NotEmpty(t, result.NextCursor)

	// Page 2: remaining items.
	result2, err := store.List(ctx, ActivityQuery{WorkspaceID: "ws-1", Limit: 3, Cursor: result.NextCursor})
	require.NoError(t, err)
	assert.Len(t, result2.Activities, 2)
	assert.Empty(t, result2.NextCursor)
}

func TestActivityStore_NilData(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()

	a := &Activity{
		WorkspaceID: "ws-1",
		ActorID:     "user-1",
		Type:        ActivityFlowCompleted,
		Summary:     "flow completed",
	}
	require.NoError(t, store.Create(ctx, a))

	result, err := store.List(ctx, ActivityQuery{WorkspaceID: "ws-1"})
	require.NoError(t, err)
	require.Len(t, result.Activities, 1)
	assert.NotNil(t, result.Activities[0].Data)
}

func TestActivityStore_TypesFilter(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()

	for _, typ := range []ActivityType{
		ActivityReviewAssigned, ActivityReviewDecided,
		ActivityTaskCreated, ActivityTaskCompleted,
		ActivityBlockTranslated, ActivityFlowCompleted,
	} {
		require.NoError(t, store.Create(ctx, &Activity{
			WorkspaceID: "ws-1", ActorID: "u1", Type: typ, Summary: string(typ),
		}))
	}

	types := func(as []Activity) []string {
		out := make([]string, 0, len(as))
		for _, a := range as {
			out = append(out, string(a.Type))
		}
		return out
	}

	t.Run("ORs one prefix per entry", func(t *testing.T) {
		result, err := store.List(ctx, ActivityQuery{
			WorkspaceID: "ws-1",
			Types:       []string{"review", "task"},
		})
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{
			"review.assigned", "review.decided", "task.created", "task.completed",
		}, types(result.Activities))
	})

	t.Run("an exact type matches only itself", func(t *testing.T) {
		result, err := store.List(ctx, ActivityQuery{
			WorkspaceID: "ws-1",
			Types:       []string{"review.decided"},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"review.decided"}, types(result.Activities))
	})

	t.Run("types overrides the single prefix", func(t *testing.T) {
		result, err := store.List(ctx, ActivityQuery{
			WorkspaceID: "ws-1",
			Type:        "block",
			Types:       []string{"flow"},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"flow.completed"}, types(result.Activities))
	})

	t.Run("all-empty types is no filter", func(t *testing.T) {
		result, err := store.List(ctx, ActivityQuery{
			WorkspaceID: "ws-1",
			Types:       []string{""},
		})
		require.NoError(t, err)
		assert.Len(t, result.Activities, 6)
	})
}

// Rows that share a created_at across a page boundary are each returned once.
// Paging on created_at alone skipped every row the page did not reach.
func TestActivityStore_PagesRowsSharingATimestamp(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()

	at := time.Date(2026, 11, 14, 9, 30, 0, 0, time.UTC)
	const total = 23
	var want []string
	for range total {
		a := &Activity{
			WorkspaceID: "ws-1", ActorID: "user-1",
			Type: ActivityProjectUpdated, Summary: "updated", CreatedAt: at,
		}
		require.NoError(t, store.Create(ctx, a))
		want = append(want, a.ID)
	}

	seen := map[string]int{}
	cursor := ""
	for pages := 0; ; pages++ {
		require.Less(t, pages, total, "paging did not terminate")
		res, err := store.List(ctx, ActivityQuery{WorkspaceID: "ws-1", Limit: 5, Cursor: cursor})
		require.NoError(t, err)
		for _, a := range res.Activities {
			seen[a.ID]++
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}

	assert.Len(t, seen, total)
	for _, id := range want {
		assert.Equal(t, 1, seen[id], "activity %s", id)
	}
}

func TestActivityStore_KeepsSubSecondTime(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()

	at := time.Date(2026, 11, 14, 9, 30, 0, 123456789, time.UTC)
	a := &Activity{WorkspaceID: "ws-1", ActorID: "u", Type: ActivityProjectUpdated, CreatedAt: at}
	require.NoError(t, store.Create(ctx, a))
	assert.Equal(t, at.Truncate(time.Microsecond), a.CreatedAt)

	res, err := store.List(ctx, ActivityQuery{WorkspaceID: "ws-1"})
	require.NoError(t, err)
	require.Len(t, res.Activities, 1)
	assert.True(t, a.CreatedAt.Equal(res.Activities[0].CreatedAt),
		"stored %s, read %s", a.CreatedAt, res.Activities[0].CreatedAt)
}

func TestActivityStore_RejectsForeignCursor(t *testing.T) {
	store := newTestActivityStore(t)
	for _, c := range []string{"2026-11-14T09:30:00Z", "not base64!", "bm8tc2VwYXJhdG9y"} {
		_, err := store.List(t.Context(), ActivityQuery{WorkspaceID: "ws-1", Cursor: c})
		assert.ErrorIs(t, err, ErrInvalidActivityCursor, c)
	}
}

// A row is filed under the id of its workspace, and an older one under its key.
// The list and the unseen count of the workspace have both.
func TestActivityStore_ListsRowsUnderTheKeyToo(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()
	storekeytest.Workspace(t, store.db, "ws-uuid-1", "acme")

	for _, key := range []string{"acme", "ws-uuid-1", "other"} {
		require.NoError(t, store.Create(ctx, &Activity{
			WorkspaceID: key, ActorID: "u", Type: ActivityProjectUpdated, Summary: key,
		}))
	}

	res, err := store.List(ctx, ActivityQuery{WorkspaceID: "ws-uuid-1"})
	require.NoError(t, err)
	require.Len(t, res.Activities, 2)
	for _, a := range res.Activities {
		assert.Equal(t, "ws-uuid-1", a.WorkspaceID, "an answer names the workspace by its id")
	}

	require.NoError(t, store.SetActivitySeenAt(ctx, "u", "ws-uuid-1", time.Now().Add(-time.Hour)))
	n, err := store.CountNewActivities(ctx, "u", "ws-uuid-1", nil)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
}

// The address of one workspace is the id of another one. A row filed under that
// name goes to the workspace of its project, and one of no project to neither.
func TestActivityStore_ANameOfTwoWorkspaces(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()
	storekeytest.Workspace(t, store.db, "id-acme", "k3v9x2mq")
	storekeytest.Workspace(t, store.db, "k3v9x2mq", "globex")
	projects := map[string]string{"p-acme": "id-acme", "p-globex": "k3v9x2mq"}
	for project, ws := range projects {
		_, err := store.db.ExecContext(ctx, `INSERT INTO projects (id, name, workspace_id) VALUES ($1, $1, $2)`, project, ws)
		require.NoError(t, err)
	}
	for _, row := range []struct{ name, project, summary string }{
		{"k3v9x2mq", "p-acme", "acme, by address"},
		{"id-acme", "p-acme", "acme, by id"},
		{"id-acme", "", "acme, by id, no project"},
		{"k3v9x2mq", "p-globex", "globex, by id"},
		{"globex", "p-globex", "globex, by address"},
		{"globex", "", "globex, by address, no project"},
		{"k3v9x2mq", "", "nobody's"},
		{"k3v9x2mq", "p-gone", "nobody's, of a project that is gone"},
	} {
		require.NoError(t, store.Create(ctx, &Activity{
			WorkspaceID: row.name, ProjectID: row.project, ActorID: "u", Type: ActivityProjectUpdated, Summary: row.summary,
		}))
	}
	for ws, want := range map[string][]string{
		"id-acme":  {"acme, by address", "acme, by id", "acme, by id, no project"},
		"k3v9x2mq": {"globex, by id", "globex, by address", "globex, by address, no project"},
	} {
		res, err := store.List(ctx, ActivityQuery{WorkspaceID: ws})
		require.NoError(t, err)
		var got []string
		for _, a := range res.Activities {
			got = append(got, a.Summary)
			assert.Equal(t, ws, a.WorkspaceID)
		}
		assert.ElementsMatch(t, want, got)

		require.NoError(t, store.SetActivitySeenAt(ctx, "u", ws, time.Now().Add(-time.Hour)))
		unseen, err := store.CountNewActivities(ctx, "u", ws, nil)
		require.NoError(t, err)
		assert.Equal(t, len(want), unseen)
	}
}

// ProjectIDs keeps a listing and the count of unseen rows to a set of projects. An empty set matches no row, and an empty id in the set
// matches the rows filed under no project.
func TestActivityStore_ProjectSet(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()
	for _, pid := range []string{"a", "b", ""} {
		require.NoError(t, store.Create(ctx, &Activity{
			WorkspaceID: "acme", ProjectID: pid, ActorID: "u", Type: ActivityItemPushed, Summary: pid,
		}))
	}
	require.NoError(t, store.SetActivitySeenAt(ctx, "u", "acme", time.Now().Add(-time.Hour)))
	for _, tc := range []struct {
		name string
		set  []string
		want int
	}{
		{"unrestricted", nil, 3},
		{"one project", []string{"a"}, 1},
		{"two projects", []string{"a", "b"}, 2},
		{"one project and no project", []string{"a", ""}, 2},
		{"no project", []string{""}, 1},
		{"empty set", []string{}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := store.List(ctx, ActivityQuery{WorkspaceID: "acme", ProjectIDs: tc.set})
			require.NoError(t, err)
			assert.Len(t, res.Activities, tc.want)

			unseen, err := store.CountNewActivities(ctx, "u", "acme", tc.set)
			require.NoError(t, err)
			assert.Equal(t, tc.want, unseen)
		})
	}
}

// A roll-up row counts each item once, however often it is filed, and an item
// filed again is the newest again.
func TestActivityStore_RollupCountsAnItemOnce(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	file := func(minute int, count string, items ...RollupItem) {
		t.Helper()
		require.NoError(t, store.AddToRollup(ctx, &Activity{
			ID: "row", WorkspaceID: "acme", ProjectID: "a", ActorID: "u", Kind: FeedKindReviewSummary,
			Type: ActivityReviewSummary, CreatedAt: at.Add(time.Duration(minute) * time.Minute), Counts: map[string]int{count: 1},
		}, items...))
	}
	one := RollupItem{ID: "e1", BlockID: "b1", Locale: "nb"}
	two := RollupItem{ID: "e2", BlockID: "b2", Locale: "nb"}
	file(0, "edited", one, two)
	file(1, "edited", one)
	file(2, "approved", RollupItem{ID: "d1", BlockID: "b2", Locale: "nb"})
	file(3, "approved", RollupItem{ID: "bulk"})
	file(4, "edited", one, one)

	row, err := store.Get(ctx, "row")
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"edited": 2, "approved": 2}, row.Counts)
	assert.True(t, row.CreatedAt.Equal(at), "the row keeps the time of its first item")

	texts, err := store.RollupTexts(ctx, []string{"row", "unknown"}, 5)
	require.NoError(t, err)
	require.Len(t, texts["row"], 2, "an item about no single text is none")
	assert.Equal(t, []string{"b1", "b2"}, []string{texts["row"][0].BlockID, texts["row"][1].BlockID}, "newest first")
	assert.True(t, texts["row"][0].At.Equal(at.Add(4*time.Minute)))
	assert.Empty(t, texts["unknown"])

	texts, err = store.RollupTexts(ctx, []string{"row"}, 1)
	require.NoError(t, err)
	assert.Len(t, texts["row"], 1)

	counts, err := store.RollupTextCounts(ctx, []string{"row", "unknown"})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"row": 3}, counts, "two texts, one of them changed and approved, and one approved in bulk")

	require.NoError(t, store.AddToRollup(ctx, &Activity{ID: "none"}))
	row, err = store.Get(ctx, "none")
	require.NoError(t, err)
	assert.Nil(t, row, "a row that counts nothing is not made")
	require.Error(t, store.AddToRollup(ctx, &Activity{ID: "none"}, RollupItem{BlockID: "b1"}))
}

// News leaves out what tells a reader nothing, and nothing else.
func TestActivityStore_News(t *testing.T) {
	store := newTestActivityStore(t)
	ctx := t.Context()
	for _, a := range []Activity{
		{Summary: "quiet run", Kind: FeedKindConvergenceActivity, Type: ActivityWorkRechecked, Data: map[string]string{"state": "converged"}, Counts: map[string]int{"produced": 0}},
		{Summary: "quiet run with no state", Kind: FeedKindConvergenceRun, Type: ActivityWorkRechecked},
		{Summary: "drafted", Kind: FeedKindConvergenceActivity, Type: ActivityWorkRechecked, Data: map[string]string{"state": "converged"}, Counts: map[string]int{"produced": 3}},
		{Summary: "waits for a review as before", Kind: FeedKindConvergenceActivity, Type: ActivityWorkRechecked, Data: map[string]string{"state": "parked", "stall_reason": "checks_failing"}},
		{Summary: "stopped", Kind: FeedKindConvergenceActivity, Type: ActivityWorkRechecked, Data: map[string]string{"state": "parked", "stall_reason": "needs_credits"}},
		{Summary: "opened", Kind: FeedKindChangeSet, Type: ActivityChangeSetOpened},
		{Summary: "replaced", Kind: FeedKindChangeSet, Type: ActivityChangeSetSuperseded},
		{Summary: "sent", Kind: FeedKindChangeSet, Type: "changeset.submitted"},
		{Summary: "push", Kind: FeedKindPush, Type: ActivityItemPushed},
	} {
		a.WorkspaceID, a.ActorID = "acme", "u"
		require.NoError(t, store.Create(ctx, &a))
	}
	res, err := store.List(ctx, ActivityQuery{WorkspaceID: "acme", FeedOnly: true, News: true, Limit: 20})
	require.NoError(t, err)
	var told []string
	for _, a := range res.Activities {
		told = append(told, a.Summary)
	}
	assert.ElementsMatch(t, []string{"drafted", "stopped", "sent", "push"}, told)
	res, err = store.List(ctx, ActivityQuery{WorkspaceID: "acme", FeedOnly: true, Limit: 20})
	require.NoError(t, err)
	assert.Len(t, res.Activities, 9, "without News every row is listed")
}

// Version 121 names the text of the decisions filed before it, from the audit
// log. Running it again changes nothing.
func TestMigrations_RollupTexts121(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	for _, q := range []string{
		`DROP INDEX idx_activity_rollup_events_activity`,
		`ALTER TABLE activity_rollup_events DROP COLUMN block_id, DROP COLUMN locale`,
		`INSERT INTO activity_rollup_events (event_id, activity_id) VALUES ('e1', 'row'), ('e2', 'row'), ('e3', 'row')`,
		`INSERT INTO audit_log (event_id, event_type, resource_type, resource_id, data) VALUES
			('e1', 'review.decided', 'block', 'b1', '{"locale":"nb"}'),
			('e2', 'review.bulk_approved', 'project', 'p1', '{"locale":"nb"}'),
			('', 'review.decided', 'block', 'b9', '{"locale":"nb"}')`,
		`DELETE FROM store_schema_migrations WHERE version >= 121`,
	} {
		_, err := s.db.ExecContext(ctx, q)
		require.NoError(t, err, q)
	}
	for range 2 {
		require.NoError(t, storage.MigratePostgresNS(s.db, "store_schema_migrations", Migrations))
	}
	texts, err := NewActivityStore(s.db.DB).RollupTexts(ctx, []string{"row"}, 10)
	require.NoError(t, err)
	require.Len(t, texts["row"], 1)
	assert.Equal(t, "b1", texts["row"][0].BlockID)
	assert.Equal(t, "nb", texts["row"][0].Locale)
}
