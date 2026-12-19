package store

import (
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

func newTestReviewStore(t *testing.T) (*ReviewQueueStore, *PostgresStore) {
	t.Helper()
	db := pgtest.NewTestDB(t)
	s, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)

	rq := NewReviewQueueStore(db.DB)
	return rq, s
}

func createReviewProject(t *testing.T, s *PostgresStore) *platstore.Project {
	t.Helper()
	p := &platstore.Project{
		Name:                  "Test Project",
		DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages:       []model.LocaleID{model.LocaleFrench},
		Properties:            map[string]string{},
	}
	require.NoError(t, s.CreateProject(t.Context(), p))
	return p
}

func TestReviewQueueStore_CreateAndGet(t *testing.T) {
	rq, cs := newTestReviewStore(t)
	proj := createReviewProject(t, cs)
	ctx := t.Context()

	item := &ReviewItem{
		ProjectID: proj.ID,
		Type:      ReviewItemEntityReview,
		Data:      json.RawMessage(`{"text":"Dashboard","definition":"Main screen"}`),
		Occurrences: []Occurrence{
			{BlockID: "b1", FilePath: "en.json", Start: 5, End: 14, Context: "The Dashboard shows..."},
		},
		Confidence: 0.88,
		Locale:     "en-US",
		PushID:     "push-1",
	}

	err := rq.CreateItem(ctx, item)
	require.NoError(t, err)
	assert.NotEmpty(t, item.ID)
	assert.False(t, item.CreatedAt.IsZero())

	got, err := rq.GetItem(ctx, proj.ID, item.ID)
	require.NoError(t, err)
	assert.Equal(t, item.ID, got.ID)
	assert.Equal(t, proj.ID, got.ProjectID)
	assert.Equal(t, ReviewItemEntityReview, got.Type)
	assert.Equal(t, ReviewItemPending, got.Status)
	assert.Equal(t, 0.88, got.Confidence)
	assert.Equal(t, "en-US", got.Locale)
	assert.Len(t, got.Occurrences, 1)
	assert.Equal(t, "b1", got.Occurrences[0].BlockID)
}

func TestReviewQueueStore_ListWithFilters(t *testing.T) {
	rq, cs := newTestReviewStore(t)
	proj := createReviewProject(t, cs)
	ctx := t.Context()

	// Create mixed items.
	items := []ReviewItem{
		{ProjectID: proj.ID, Type: ReviewItemEntityReview, Data: json.RawMessage(`{"text":"Dashboard"}`), Confidence: 0.9, Locale: "en-US"},
		{ProjectID: proj.ID, Type: ReviewItemEntityReview, Data: json.RawMessage(`{"text":"John"}`), Confidence: 0.95, Locale: "en-US"},
		{ProjectID: proj.ID, Type: ReviewItemEntityReview, Data: json.RawMessage(`{"text":"Workflow"}`), Confidence: 0.3, Locale: "fr-FR"},
	}
	for i := range items {
		require.NoError(t, rq.CreateItem(ctx, &items[i]))
	}

	t.Run("all items", func(t *testing.T) {
		result, err := rq.ListItems(ctx, ReviewQueueQuery{ProjectID: proj.ID})
		require.NoError(t, err)
		assert.Equal(t, 3, result.Total)
		assert.Len(t, result.Items, 3)
		assert.Equal(t, 3, result.Remaining)
	})

	t.Run("filter by type", func(t *testing.T) {
		result, err := rq.ListItems(ctx, ReviewQueueQuery{ProjectID: proj.ID, Type: ReviewItemEntityReview})
		require.NoError(t, err)
		assert.Equal(t, 3, result.Total)
		result, err = rq.ListItems(ctx, ReviewQueueQuery{ProjectID: proj.ID, Type: "term_candidate"})
		require.NoError(t, err)
		assert.Zero(t, result.Total)
	})

	t.Run("filter by locale", func(t *testing.T) {
		result, err := rq.ListItems(ctx, ReviewQueueQuery{ProjectID: proj.ID, Locale: "fr-FR"})
		require.NoError(t, err)
		assert.Equal(t, 1, result.Total)
		assert.Equal(t, "fr-FR", result.Items[0].Locale)
	})

	t.Run("limit", func(t *testing.T) {
		result, err := rq.ListItems(ctx, ReviewQueueQuery{ProjectID: proj.ID, Limit: 2})
		require.NoError(t, err)
		assert.Len(t, result.Items, 2)
		assert.NotEmpty(t, result.NextCursor)
	})
}

func TestReviewQueueStore_Decide(t *testing.T) {
	rq, cs := newTestReviewStore(t)
	proj := createReviewProject(t, cs)
	ctx := t.Context()

	item := &ReviewItem{
		ProjectID: proj.ID, Type: ReviewItemEntityReview,
		Data: json.RawMessage(`{"text":"Dashboard"}`), Confidence: 0.9, Locale: "en-US",
	}
	require.NoError(t, rq.CreateItem(ctx, item))

	t.Run("approve", func(t *testing.T) {
		err := rq.Decide(ctx, proj.ID, item.ID, DecideRequest{
			Decision: "approve",
			Comment:  "Looks good",
			UserID:   "user-1",
			Edits:    json.RawMessage(`{"definition":"Updated definition"}`),
		})
		require.NoError(t, err)

		got, err := rq.GetItem(ctx, proj.ID, item.ID)
		require.NoError(t, err)
		assert.Equal(t, ReviewItemApproved, got.Status)
		assert.Equal(t, "user-1", got.DecidedBy)
		assert.NotNil(t, got.DecidedAt)
		assert.Equal(t, "Looks good", got.Comment)
	})

	t.Run("already decided fails", func(t *testing.T) {
		err := rq.Decide(ctx, proj.ID, item.ID, DecideRequest{
			Decision: "reject", UserID: "user-2",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "already decided")
	})
}

func TestReviewQueueStore_BatchDecide(t *testing.T) {
	rq, cs := newTestReviewStore(t)
	proj := createReviewProject(t, cs)
	ctx := t.Context()

	var ids []string
	for range 5 {
		item := &ReviewItem{
			ProjectID: proj.ID, Type: ReviewItemEntityReview,
			Data: json.RawMessage(`{"text":"entity"}`), Confidence: 0.9, Locale: "en-US",
		}
		require.NoError(t, rq.CreateItem(ctx, item))
		ids = append(ids, item.ID)
	}

	decided, err := rq.BatchDecide(ctx, proj.ID, ids[:3], DecideRequest{
		Decision: "approve", UserID: "user-1",
	})
	require.NoError(t, err)
	assert.Equal(t, ids[:3], decided)

	// Remaining should be 2.
	result, err := rq.ListItems(ctx, ReviewQueueQuery{ProjectID: proj.ID, Status: ReviewItemPending})
	require.NoError(t, err)
	assert.Equal(t, 2, result.Total)
}

// Every read and write by item id answers only within the project it names.
func TestReviewQueueStore_OtherProjectsItem(t *testing.T) {
	rq, cs := newTestReviewStore(t)
	proj := createReviewProject(t, cs)
	other := createReviewProject(t, cs)
	ctx := t.Context()

	item := &ReviewItem{
		ProjectID: proj.ID, Type: ReviewItemEntityReview,
		Data:        json.RawMessage(`{"text":"Acme"}`),
		Occurrences: []Occurrence{{BlockID: "b1"}, {BlockID: "b2"}},
		Locale:      "en-US",
	}
	require.NoError(t, rq.CreateItem(ctx, item))

	_, err := rq.GetItem(ctx, other.ID, item.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.Error(t, rq.Decide(ctx, other.ID, item.ID, DecideRequest{Decision: "approve", UserID: "u"}))
	decided, err := rq.BatchDecide(ctx, other.ID, []string{item.ID}, DecideRequest{Decision: "approve", UserID: "u"})
	require.NoError(t, err)
	assert.Empty(t, decided)
	require.Error(t, rq.Assign(ctx, other.ID, item.ID, "u"))
	_, err = rq.SplitItem(ctx, other.ID, item.ID, []string{"b2"})
	require.ErrorIs(t, err, sql.ErrNoRows)

	got, err := rq.GetItem(ctx, proj.ID, item.ID)
	require.NoError(t, err)
	assert.Equal(t, ReviewItemPending, got.Status)
	assert.Empty(t, got.AssignedTo)
	assert.Len(t, got.Occurrences, 2)
}

func TestReviewQueueStore_Assign(t *testing.T) {
	rq, cs := newTestReviewStore(t)
	proj := createReviewProject(t, cs)
	ctx := t.Context()

	item := &ReviewItem{
		ProjectID: proj.ID, Type: ReviewItemEntityReview,
		Data: json.RawMessage(`{"text":"API"}`), Confidence: 0.85, Locale: "en-US",
	}
	require.NoError(t, rq.CreateItem(ctx, item))

	err := rq.Assign(ctx, proj.ID, item.ID, "reviewer-1")
	require.NoError(t, err)

	got, err := rq.GetItem(ctx, proj.ID, item.ID)
	require.NoError(t, err)
	assert.Equal(t, ReviewItemAssigned, got.Status)
	assert.Equal(t, "reviewer-1", got.AssignedTo)
}

func TestReviewQueueStore_SplitItem(t *testing.T) {
	rq, cs := newTestReviewStore(t)
	proj := createReviewProject(t, cs)
	ctx := t.Context()

	item := &ReviewItem{
		ProjectID: proj.ID, Type: ReviewItemEntityReview,
		Data: json.RawMessage(`{"text":"bank"}`),
		Occurrences: []Occurrence{
			{BlockID: "b1", Context: "river bank"},
			{BlockID: "b2", Context: "bank account"},
			{BlockID: "b3", Context: "blood bank"},
		},
		Confidence: 0.7, Locale: "en-US",
	}
	require.NoError(t, rq.CreateItem(ctx, item))

	// Split b2 into a separate item.
	newItem, err := rq.SplitItem(ctx, proj.ID, item.ID, []string{"b2"})
	require.NoError(t, err)
	assert.NotEqual(t, item.ID, newItem.ID)
	assert.Len(t, newItem.Occurrences, 1)
	assert.Equal(t, "b2", newItem.Occurrences[0].BlockID)

	// Original should have 2 remaining.
	original, err := rq.GetItem(ctx, proj.ID, item.ID)
	require.NoError(t, err)
	assert.Len(t, original.Occurrences, 2)
}

func TestReviewQueueStore_SplitItem_InvalidSplit(t *testing.T) {
	rq, cs := newTestReviewStore(t)
	proj := createReviewProject(t, cs)
	ctx := t.Context()

	item := &ReviewItem{
		ProjectID: proj.ID, Type: ReviewItemEntityReview,
		Data:        json.RawMessage(`{"text":"term"}`),
		Occurrences: []Occurrence{{BlockID: "b1"}},
		Confidence:  0.8, Locale: "en-US",
	}
	require.NoError(t, rq.CreateItem(ctx, item))

	// Can't split all occurrences (would leave original empty).
	_, err := rq.SplitItem(ctx, proj.ID, item.ID, []string{"b1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "both items")
}

// Version 46 takes the term candidates out of the review queue and drops the
// list of rejected terms, and leaves the entity reviews where they are.
func TestReviewQueueStore_TermCandidatesLeave(t *testing.T) {
	rq, cs := newTestReviewStore(t)
	proj := createReviewProject(t, cs)
	ctx := t.Context()

	entity := &ReviewItem{ProjectID: proj.ID, Type: ReviewItemEntityReview, Data: json.RawMessage(`{"text":"Acme"}`), Locale: "en-US"}
	require.NoError(t, rq.CreateItem(ctx, entity))
	candidate := &ReviewItem{ProjectID: proj.ID, Type: "term_candidate", Data: json.RawMessage(`{"text":"Dashboard"}`), Locale: "en-US"}
	require.NoError(t, rq.CreateItem(ctx, candidate))
	_, err := cs.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS rejected_terms (project_id TEXT, term_text TEXT, locale TEXT)`)
	require.NoError(t, err)

	var v46 string
	for _, m := range Migrations {
		if m.Version == 46 {
			v46 = m.SQL
		}
	}
	require.NotEmpty(t, v46)
	_, err = cs.db.ExecContext(ctx, v46)
	require.NoError(t, err, "the migration runs again on a database it already ran on")

	result, err := rq.ListItems(ctx, ReviewQueueQuery{ProjectID: proj.ID})
	require.NoError(t, err)
	require.Len(t, result.Items, 1)
	assert.Equal(t, entity.ID, result.Items[0].ID)
	var held int
	require.NoError(t, cs.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = 'rejected_terms'`).Scan(&held))
	assert.Zero(t, held)
}

func TestReviewQueueStore_DNTEntries(t *testing.T) {
	rq, cs := newTestReviewStore(t)
	proj := createReviewProject(t, cs)
	ctx := t.Context()

	require.NoError(t, rq.AddDNTEntry(ctx, proj.ID, "Acme Corp", "entity:organization", "en-US", "llm"))
	require.NoError(t, rq.AddDNTEntry(ctx, proj.ID, "March 15", "entity:date", "en-US", "ner"))

	entries, err := rq.ListDNTEntries(ctx, proj.ID)
	require.NoError(t, err)
	assert.Len(t, entries, 2)
	assert.Equal(t, "Acme Corp", entries[0].Text)
	assert.Equal(t, "March 15", entries[1].Text)
}
