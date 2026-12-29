package jobs

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
)

// A push of many blocks ends with statistics that include them, so the reads that
// follow it are planned for its size. A small push leaves them as they are.
func TestProcessSyncPush_RefreshesTheStatisticsAfterALargePush(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	db := deps.ContentStore.(*bstore.PostgresStore).DB()
	push := func(projectID string, n int) (known int) {
		require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: projectID}))
		blocks := make([]*pb.SyncBlock, n)
		for i := range blocks {
			blocks[i] = &pb.SyncBlock{Id: fmt.Sprintf("u%d", i), ItemName: "en.json", SourceText: fmt.Sprintf("Text %d", i), Translatable: true}
		}
		require.NoError(t, ProcessSyncPushJobForTest(ctx, deps, stageSyncPush(t, deps, projectID, "job-"+projectID, blocks)))
		require.NoError(t, db.QueryRowContext(ctx, `SELECT reltuples::int FROM pg_class WHERE oid = 'blocks'::regclass`).Scan(&known))
		return known
	}
	assert.LessOrEqual(t, push("small", 2), 0, "the blocks in the statistics")
	assert.Equal(t, largePush+2, push("large", largePush), "the blocks in the statistics")
}
