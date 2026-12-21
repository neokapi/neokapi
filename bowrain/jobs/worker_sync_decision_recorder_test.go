package jobs

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	fwmemory "github.com/neokapi/neokapi/memory"
)

// A push's approval enters the content memory's history recorded by the
// pushing user. The review gate attributes an accepted verdict to that user,
// whatever decider the payload names.
func TestAPushRecordsThePusherOnTheDecisionHistory(t *testing.T) {
	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": true}}
	ctx := t.Context()
	tm, err := bmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), "ws-recorder")
	require.NoError(t, err)
	deps.MemoryResolver = MemoryResolverFunc(func(string) (fwmemory.Store, error) { return tm, nil })

	projectID := "recorder-project"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{
		ID: projectID, Name: "Recorder", DefaultSourceLanguage: "en",
	}))
	block := basisBlock("u1", "Hello", "Bonjour")
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{block}))

	approval, err := json.Marshal([]map[string]any{{
		"item": "en.json", "unit": "u1", "variant": "fr",
		"status": "established", "revision": frRevision("Bonjour"),
		"reviewState": "approved", "by": "ana", "at": "2026-12-20T10:00:00Z",
	}})
	require.NoError(t, err)
	declared := []*pb.SyncBlock{{Id: "u1", ItemName: "en.json", SourceText: "Hello", Translatable: true}}
	job := uploadPush(t, deps, "job-recorder", projectID, nil, with(
		declaring([]string{"**"}, treeOf(map[string][]*pb.SyncBlock{"en.json": declared})),
		map[string]any{
			"actor_id": "u-pusher", "actor_review": PushReviewReach{Review: true},
			"decisions": json.RawMessage(approval),
		}))
	require.NoError(t, ProcessSyncPushJobForTest(ctx, deps, job.ID))

	entries, err := tm.Entries(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the approval promoted the pair")
	require.Len(t, entries[0].Decisions, 1)
	d := entries[0].Decisions[0]
	assert.Equal(t, "u-pusher", d.DecidedBy, "the gate names the authenticated pusher, not the payload's decider")
	assert.Equal(t, "u-pusher", d.RecordedBy, "the user whose push recorded it")
	assert.False(t, d.Imported)
}
