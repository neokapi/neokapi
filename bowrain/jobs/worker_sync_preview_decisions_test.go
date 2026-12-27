package jobs

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// A preview carries content only. One that carries a decision record, here
// an approval naming a reviewer as its decider, is refused by the worker as
// the commit refuses it, and the overlay's ledger holds nothing a client
// named.
func TestPreviewPushCarryingDecisionsIsRefused(t *testing.T) {
	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": true}}
	ctx := t.Context()

	projectID := "preview-decisions-project"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: "Preview decisions"}))

	blocks := []*pb.SyncBlock{{Id: "b1", ItemName: "en.json", SourceText: "Hello", Translatable: true}}
	claimed, err := json.Marshal([]map[string]any{{
		"item": "en.json", "unit": "u1", "variant": "fr",
		"status": "established", "revision": "r:00000000000000t1",
		"reviewState": "approved", "by": "reviewer@example.com",
		"at": "2099-01-01T00:00:00Z", "updated": "2099-01-01T00:00:00Z",
	}})
	require.NoError(t, err)
	job := uploadPush(t, deps, "job-preview-decisions", projectID, blocks, with(
		declaring([]string{"**"}, treeOf(map[string][]*pb.SyncBlock{"en.json": blocks})),
		map[string]any{
			"stream":    "pr/7",
			"preview":   true,
			"origin":    venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"},
			"actor_id":  "u-reviewer",
			"decisions": json.RawMessage(claimed),
		}))

	err = ProcessSyncPushJobForTest(ctx, deps, job.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "contains decisions, writes or translations")

	ledger, err := deps.ContentStore.(store.DecisionStore).ListUnitDecisions(ctx, projectID, "pr/7")
	require.NoError(t, err)
	assert.Empty(t, ledger, "no decision a preview names reaches the overlay")
}
