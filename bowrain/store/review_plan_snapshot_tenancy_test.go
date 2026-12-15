package store_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// A change marked for a workspace reaches that workspace's snapshots only.
// Workspace "ws-a" has the slug "ws-b", which is also workspace "ws-b"'s id:
// marking "ws-b" leaves workspace A's snapshot alone. A legacy snapshot with no
// workspace id is reached through the slug its workspace holds.
func TestMarkReviewPlanSnapshotsChanged_MatchesWorkspacesByID(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	as, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	require.NoError(t, as.CreateWorkspace(ctx, &platauth.Workspace{ID: "ws-a", Name: "A", Slug: "ws-b", Type: platauth.WorkspaceTypeTeam}))
	require.NoError(t, as.CreateWorkspace(ctx, &platauth.Workspace{ID: "ws-b", Name: "B", Slug: "bee", Type: platauth.WorkspaceTypeTeam}))

	settle := func(projectID, wsID, slug string) {
		t.Helper()
		require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
			ID: projectID, Name: projectID, DefaultSourceLanguage: "en", WorkspaceID: wsID, Properties: map[string]string{},
		}))
		claim, ok, err := cs.ClaimReviewPlanSnapshot(ctx, projectID, "main", wsID, slug, time.Minute)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, cs.CompleteReviewPlanSnapshot(ctx, claim, []byte("{}"), time.Now(), 0))
	}
	settle("p-a", "ws-a", "ws-b")
	settle("p-b", "ws-b", "bee")
	settle("p-legacy-b", "", "bee")
	changed := func(projectID string) bool {
		t.Helper()
		snap, err := cs.GetReviewPlanSnapshot(ctx, projectID, "main")
		require.NoError(t, err)
		require.NotNil(t, snap)
		return snap.Changed
	}
	require.False(t, changed("p-a"))

	require.NoError(t, cs.MarkReviewPlanSnapshotsChanged(ctx, nil, []string{"ws-b"}))
	assert.False(t, changed("p-a"), "workspace A's slug spells B's id, and A's snapshot stays as it was")
	assert.True(t, changed("p-b"))
	assert.True(t, changed("p-legacy-b"), "a legacy row is reached through its workspace's slug")
}
