package store

import (
	"database/sql"
	"testing"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestTaskStore(t *testing.T) *TaskStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	_, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	return NewTaskStore(db.DB)
}

func TestTaskStore_CreateAndGet(t *testing.T) {
	store := newTestTaskStore(t)
	ctx := t.Context()

	t.Run("create and get", func(t *testing.T) {
		task := &Task{
			WorkspaceID: "ws-1",
			ProjectID:   "proj-1",
			Type:        TaskTranslate,
			Priority:    TaskPriorityHigh,
			Title:       "Translate homepage",
			Description: "French translation needed",
			AssigneeID:  "user-2",
			CreatedBy:   "user-1",
		}
		err := store.Create(ctx, task)
		require.NoError(t, err)
		assert.NotEmpty(t, task.ID)
		assert.Equal(t, TaskStatusOpen, task.Status)

		got, err := store.Get(ctx, "ws-1", task.ID)
		require.NoError(t, err)
		assert.Equal(t, task.Title, got.Title)
		assert.Equal(t, TaskPriorityHigh, got.Priority)
		assert.Equal(t, "user-2", got.AssigneeID)
	})
}

func TestTaskStore_Lifecycle(t *testing.T) {
	store := newTestTaskStore(t)
	ctx := t.Context()

	task := &Task{
		WorkspaceID: "ws-1",
		ProjectID:   "proj-1",
		Type:        TaskTranslate,
		Title:       "Lifecycle test",
		CreatedBy:   "user-1",
	}
	require.NoError(t, store.Create(ctx, task))
	assert.Equal(t, TaskStatusOpen, task.Status)

	t.Run("complete sets completed", func(t *testing.T) {
		err := store.Complete(ctx, "ws-1", task.ID, "user-2")
		require.NoError(t, err)

		got, err := store.Get(ctx, "ws-1", task.ID)
		require.NoError(t, err)
		assert.Equal(t, TaskStatusCompleted, got.Status)
		assert.Equal(t, "user-2", got.CompletedBy)
		assert.NotNil(t, got.CompletedAt)
	})

	t.Run("cannot complete already completed task", func(t *testing.T) {
		// Complete is a no-op for already completed tasks (WHERE status IN clause).
		err := store.Complete(ctx, "ws-1", task.ID, "user-3")
		require.NoError(t, err)

		got, err := store.Get(ctx, "ws-1", task.ID)
		require.NoError(t, err)
		assert.Equal(t, "user-2", got.CompletedBy) // unchanged
	})
}

func TestTaskStore_ListFilters(t *testing.T) {
	store := newTestTaskStore(t)
	ctx := t.Context()

	// Create tasks with different attributes.
	tasks := []*Task{
		{WorkspaceID: "ws-1", ProjectID: "proj-1", Type: TaskTranslate, Title: "T1", AssigneeID: "user-1", CreatedBy: "user-0", Priority: TaskPriorityHigh},
		{WorkspaceID: "ws-1", ProjectID: "proj-1", Type: TaskReview, Title: "T2", AssigneeID: "user-2", CreatedBy: "user-0", Priority: TaskPriorityNormal},
		{WorkspaceID: "ws-1", ProjectID: "proj-2", Type: TaskTranslate, Title: "T3", AssigneeID: "user-1", CreatedBy: "user-0", Priority: TaskPriorityUrgent},
	}
	for _, task := range tasks {
		require.NoError(t, store.Create(ctx, task))
	}

	t.Run("filter by workspace", func(t *testing.T) {
		result, err := store.List(ctx, TaskQuery{WorkspaceID: "ws-1"})
		require.NoError(t, err)
		assert.Len(t, result.Tasks, 3)
	})

	t.Run("filter by project", func(t *testing.T) {
		result, err := store.List(ctx, TaskQuery{WorkspaceID: "ws-1", ProjectID: "proj-1"})
		require.NoError(t, err)
		assert.Len(t, result.Tasks, 2)
	})

	t.Run("filter by type", func(t *testing.T) {
		result, err := store.List(ctx, TaskQuery{WorkspaceID: "ws-1", Type: string(TaskReview)})
		require.NoError(t, err)
		assert.Len(t, result.Tasks, 1)
		assert.Equal(t, "T2", result.Tasks[0].Title)
	})
}

// Pages follow each other by the cursor until every task was listed once.
func TestTaskStore_ListPages(t *testing.T) {
	store := newTestTaskStore(t)
	ctx := t.Context()
	want := []string{"third", "second", "first"}
	for _, title := range []string{"first", "second", "third"} {
		require.NoError(t, store.Create(ctx, &Task{WorkspaceID: "ws-1", ProjectID: "proj-1", Type: TaskReview, Title: title, CreatedBy: "u0"}))
	}

	var got []string
	q := TaskQuery{WorkspaceID: "ws-1", Limit: 1}
	for range want {
		page, err := store.List(ctx, q)
		require.NoError(t, err)
		require.Len(t, page.Tasks, 1)
		got, q.Cursor = append(got, page.Tasks[0].Title), page.NextCursor
	}
	assert.Equal(t, want, got)
	assert.Empty(t, q.Cursor)
}

func TestTaskStore_TypesFilter(t *testing.T) {
	store := newTestTaskStore(t)
	ctx := t.Context()

	seed := []*Task{
		{WorkspaceID: "ws-1", ProjectID: "proj-1", Type: TaskTranslate, Title: "T-translate", CreatedBy: "u0"},
		{WorkspaceID: "ws-1", ProjectID: "proj-1", Type: TaskReview, Title: "T-review", CreatedBy: "u0"},
		{WorkspaceID: "ws-1", ProjectID: "proj-1", Type: TaskReviewTerms, Title: "T-review-terms", CreatedBy: "u0"},
		{WorkspaceID: "ws-1", ProjectID: "proj-1", Type: TaskSourceReview, Title: "T-source-review", CreatedBy: "u0"},
		{WorkspaceID: "ws-2", ProjectID: "proj-9", Type: TaskReview, Title: "other-workspace", CreatedBy: "u0"},
	}
	for _, task := range seed {
		require.NoError(t, store.Create(ctx, task))
	}

	titles := func(tasks []Task) []string {
		out := make([]string, 0, len(tasks))
		for _, task := range tasks {
			out = append(out, task.Title)
		}
		return out
	}

	t.Run("matches any of the listed types", func(t *testing.T) {
		result, err := store.List(ctx, TaskQuery{
			WorkspaceID: "ws-1",
			Types: []string{
				string(TaskReview), string(TaskReviewTerms), string(TaskSourceReview),
			},
		})
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"T-review", "T-review-terms", "T-source-review"}, titles(result.Tasks))
	})

	t.Run("stays inside the workspace", func(t *testing.T) {
		result, err := store.List(ctx, TaskQuery{
			WorkspaceID: "ws-2",
			Types:       []string{string(TaskReview)},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"other-workspace"}, titles(result.Tasks))
	})

	t.Run("types overrides the single type", func(t *testing.T) {
		result, err := store.List(ctx, TaskQuery{
			WorkspaceID: "ws-1",
			Type:        string(TaskTranslate),
			Types:       []string{string(TaskReview)},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"T-review"}, titles(result.Tasks))
	})

	t.Run("empty types falls back to the single type", func(t *testing.T) {
		result, err := store.List(ctx, TaskQuery{
			WorkspaceID: "ws-1",
			Type:        string(TaskTranslate),
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"T-translate"}, titles(result.Tasks))
	})
}

// Every read and write by task id answers only within the workspace it names.
func TestTaskStore_OtherWorkspacesTask(t *testing.T) {
	store := newTestTaskStore(t)
	ctx := t.Context()
	task := &Task{WorkspaceID: "ws-1", ProjectID: "proj-1", Type: TaskReview, Title: "Mine", CreatedBy: "u0"}
	require.NoError(t, store.Create(ctx, task))

	_, err := store.Get(ctx, "ws-2", task.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.NoError(t, store.Complete(ctx, "ws-2", task.ID, "u9"))

	got, err := store.Get(ctx, "ws-1", task.ID)
	require.NoError(t, err)
	assert.Equal(t, "Mine", got.Title)
	assert.Equal(t, TaskStatusOpen, got.Status)
	assert.Empty(t, got.CompletedBy)
}
