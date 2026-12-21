package jobs

import (
	"context"
	"testing"

	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/core/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newPushJob(t *testing.T, store JobStore, pushID string) *TranslationJob {
	t.Helper()
	job := &TranslationJob{
		ID:            id.New(),
		WorkspaceSlug: "ws",
		ProjectID:     "proj",
		ItemName:      id.New() + ".json",
		TargetLocale:  "fr",
		PushID:        pushID,
		Status:        StatusQueued,
	}
	require.NoError(t, store.CreateJob(context.Background(), job))
	return job
}

// failPushJob ends a job of the push as failed with message and class, as the
// worker does.
func failPushJob(t *testing.T, store JobStore, pushID, message string, class resilience.FailureClass) {
	t.Helper()
	failPushJobQuota(t, store, pushID, message, class, false)
}

// failPushJobQuota is failPushJob with the quota flag the worker records.
func failPushJobQuota(t *testing.T, store JobStore, pushID, message string, class resilience.FailureClass, quota bool) {
	t.Helper()
	ctx := context.Background()
	j := newPushJob(t, store, pushID)
	ok, epoch, err := store.ClaimJob(ctx, j.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, store.SetErrorClass(ctx, j.ID, string(class), quota))
	owner, err := store.FailJob(ctx, j.ID, epoch, message)
	require.NoError(t, err)
	require.True(t, owner)
}

// A job stops before its AI step when another job of its push was refused on
// the platform's AI service or an exhausted quota, and carries that refusal's
// class. Other failures, running jobs and other pushes stop nothing.
func TestRefusedInBatch(t *testing.T) {
	const quota = "bedrock: converse: StatusCode: 429, ThrottlingException: Too many tokens per day, please wait before trying again."
	const outage = "openai: 401 invalid api key"

	tests := []struct {
		name       string
		seed       func(t *testing.T, store JobStore)
		noPush     bool
		wantReason string
		wantClass  resilience.FailureClass
		wantQuota  bool
	}{
		{
			// The class and the flag decide: the provider's message here
			// names no quota, and the workspace's key is no platform refusal.
			name: "a typed quota on the workspace's own key",
			seed: func(t *testing.T, s JobStore) {
				failPushJobQuota(t, s, "push-a", "bedrock: converse: refused", resilience.FailureWorkspaceAI, true)
			},
			wantReason: QuotaSkipPrefix + " (bedrock: converse: refused)",
			wantClass:  resilience.FailureWorkspaceAI,
			wantQuota:  true,
		},
		{
			name:       "a quota refusal on the platform's account",
			seed:       func(t *testing.T, s JobStore) { failPushJob(t, s, "push-a", quota, resilience.FailurePlatformAI) },
			wantReason: QuotaSkipPrefix + " (" + quota + ")",
			wantClass:  resilience.FailurePlatformAI,
		},
		{
			name:       "a quota refusal on the workspace's own key",
			seed:       func(t *testing.T, s JobStore) { failPushJob(t, s, "push-a", quota, resilience.FailureWorkspaceAI) },
			wantReason: QuotaSkipPrefix + " (" + quota + ")",
			wantClass:  resilience.FailureWorkspaceAI,
		},
		{
			name:       "the platform's AI service refused",
			seed:       func(t *testing.T, s JobStore) { failPushJob(t, s, "push-a", outage, resilience.FailurePlatformAI) },
			wantReason: refusalSkipPrefix + " (" + outage + ")",
			wantClass:  resilience.FailurePlatformAI,
		},
		{
			name: "only another skipped job",
			seed: func(t *testing.T, s JobStore) {
				failPushJob(t, s, "push-a", QuotaSkipPrefix+" ("+quota+")", resilience.FailurePlatformAI)
			},
			wantReason: QuotaSkipPrefix + " (" + quota + ")",
			wantClass:  resilience.FailurePlatformAI,
		},
		{
			name:       "the workspace's own key refused",
			seed:       func(t *testing.T, s JobStore) { failPushJob(t, s, "push-a", outage, resilience.FailureWorkspaceAI) },
			wantReason: refusalSkipPrefix + " (" + outage + ")",
			wantClass:  resilience.FailureWorkspaceAI,
		},
		{
			name: "an item's own failure",
			seed: func(t *testing.T, s JobStore) { failPushJob(t, s, "push-a", "parse the source", resilience.FailureOwn) },
		},
		{
			name: "a refusal in another push",
			seed: func(t *testing.T, s JobStore) { failPushJob(t, s, "push-b", quota, resilience.FailurePlatformAI) },
		},
		{
			name: "a running job",
			seed: func(t *testing.T, s JobStore) {
				j := newPushJob(t, s, "push-a")
				ok, _, err := s.ClaimJob(context.Background(), j.ID)
				require.NoError(t, err)
				require.True(t, ok)
			},
		},
		{
			name:   "a job of no push",
			seed:   func(t *testing.T, s JobStore) { failPushJob(t, s, "push-a", quota, resilience.FailurePlatformAI) },
			noPush: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, _ := newPgJobStore(t)
			job := newPushJob(t, store, "push-a")
			tt.seed(t, store)
			if tt.noPush {
				job.PushID = ""
			}
			got := refusedInBatch(context.Background(), store, job)
			if tt.wantReason == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tt.wantReason, got.reason)
			assert.Equal(t, tt.wantClass, got.class)
			assert.Equal(t, tt.wantQuota, got.quota)
		})
	}
}

// A queued job that a newer request joins takes that request's push, so a
// refusal in the push it was queued with no longer stops it.
func TestRefusedInBatch_AJoinedJobFollowsItsNewPush(t *testing.T) {
	store, _ := newPgJobStore(t)
	ctx := context.Background()
	job := &TranslationJob{
		ID: id.New(), WorkspaceSlug: "ws", ProjectID: "proj", ItemName: "b.json",
		TargetLocale: "fr", PushID: "push-a", Status: StatusQueued,
	}
	joined, err := store.QueueDraftJob(ctx, job)
	require.NoError(t, err)
	require.False(t, joined)
	failPushJob(t, store, "push-a", "insufficient_quota", resilience.FailurePlatformAI)
	require.NotNil(t, refusedInBatch(ctx, store, job), "queued with the refused batch")

	again := &TranslationJob{
		ID: id.New(), WorkspaceSlug: "ws", ProjectID: "proj", ItemName: "b.json",
		TargetLocale: "fr", PushID: "push-b", Status: StatusQueued,
	}
	joined, err = store.QueueDraftJob(ctx, again)
	require.NoError(t, err)
	require.True(t, joined)
	require.Equal(t, job.ID, again.ID, "the newer request joins the queued job")
	row, err := store.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Nil(t, refusedInBatch(ctx, store, row), "the job now belongs to the newer push")
}
