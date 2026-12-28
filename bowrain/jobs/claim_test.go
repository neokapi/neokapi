package jobs

import (
	"context"
	"testing"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestJobStore(t *testing.T) JobStore {
	t.Helper()
	store, err := NewJobStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	return store
}

func TestClaimJob_OnlyOneWins(t *testing.T) {
	store := newTestJobStore(t)
	ctx := t.Context()

	job := &TranslationJob{
		ID:            id.New(),
		WorkspaceSlug: "ws",
		ProjectID:     "proj",
		ItemName:      "en.json",
		TargetLocale:  "fr",
		Status:        StatusQueued,
	}
	require.NoError(t, store.CreateJob(ctx, job))

	// First claim succeeds.
	ok1, _, err := store.ClaimJob(ctx, job.ID)
	require.NoError(t, err)
	assert.True(t, ok1, "first claim should succeed")

	// Second claim fails (already processing).
	ok2, _, err := store.ClaimJob(ctx, job.ID)
	require.NoError(t, err)
	assert.False(t, ok2, "second claim should fail")

	// Verify status is processing.
	got, err := store.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusProcessing, got.Status)
}

func TestClaimJob_SkipsNonQueued(t *testing.T) {
	store := newTestJobStore(t)
	ctx := t.Context()

	job := &TranslationJob{
		ID:            id.New(),
		WorkspaceSlug: "ws",
		ProjectID:     "proj",
		ItemName:      "en.json",
		TargetLocale:  "fr",
		Status:        StatusQueued,
	}
	require.NoError(t, store.CreateJob(ctx, job))

	// Mark as completed.
	require.NoError(t, store.UpdateJobStatus(ctx, job.ID, StatusCompleted, ""))

	// Claim should fail.
	ok, _, err := store.ClaimJob(ctx, job.ID)
	require.NoError(t, err)
	assert.False(t, ok, "should not claim completed job")
}

func TestClaimExtractionJob_OnlyOneWins(t *testing.T) {
	store := newTestExtractionStore(t)
	ctx := t.Context()

	job := &ExtractionJob{
		ID:            id.New(),
		WorkspaceSlug: "ws",
		ProjectID:     "proj",
		ItemName:      "en.json",
		Status:        ExtractionStatusQueued,
	}
	require.NoError(t, store.CreateExtractionJob(ctx, job))

	ok1, epoch1, err := store.ClaimExtractionJob(ctx, job.ID)
	require.NoError(t, err)
	assert.True(t, ok1)
	assert.Positive(t, epoch1, "the winner holds a lease")

	ok2, _, err := store.ClaimExtractionJob(ctx, job.ID)
	require.NoError(t, err)
	assert.False(t, ok2)
}

// The commit of a push can arrive twice. The first one deletes its job when
// the queue rejects it, but only while no other commit sent the message and
// no worker claimed the job.
func TestDeleteUnsentJob(t *testing.T) {
	for name, tc := range map[string]struct {
		before  func(ctx context.Context, store JobStore, id string) (bool, error)
		deleted bool
	}{
		"not sent": {
			before:  func(context.Context, JobStore, string) (bool, error) { return true, nil },
			deleted: true,
		},
		"sent again": {before: func(ctx context.Context, store JobStore, id string) (bool, error) {
			return store.MarkResent(ctx, id)
		}},
		"claimed": {before: func(ctx context.Context, store JobStore, id string) (bool, error) {
			claimed, _, err := store.ClaimJob(ctx, id)
			return claimed, err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			store := newTestJobStore(t)
			require.NoError(t, store.CreateJob(ctx, &TranslationJob{ID: "push", ProjectID: "p1", ItemName: SyncPushItemName, Status: StatusQueued}))
			applied, err := tc.before(ctx, store, "push")
			require.NoError(t, err)
			require.True(t, applied)

			deleted, err := store.DeleteUnsentJob(ctx, "push")

			require.NoError(t, err)
			assert.Equal(t, tc.deleted, deleted)
			queued, err := store.MarkResent(ctx, "push")
			require.NoError(t, err)
			assert.Equal(t, name == "sent again", queued, "only a queued job takes the mark")
		})
	}
}
