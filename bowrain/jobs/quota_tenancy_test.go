package jobs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// Usage is recorded and read by workspace id. Workspace "ws-a" has the slug
// "ws-b", which is also workspace "ws-b"'s id; each workspace reads its own
// usage only. A row recorded before usage had ids is read by the key of its
// workspace.
func TestGetUsageByModel_ASlugThatSpellsAnotherWorkspacesIDReadsOnlyItsOwn(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	as, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	require.NoError(t, as.CreateWorkspace(ctx, &platauth.Workspace{ID: "ws-a", Name: "A", Slug: "ws-b", Type: platauth.WorkspaceTypeTeam}))
	require.NoError(t, as.CreateWorkspace(ctx, &platauth.Workspace{ID: "ws-b", Name: "B", Slug: "bee", Type: platauth.WorkspaceTypeTeam}))
	quota, err := NewQuotaStore(db)
	require.NoError(t, err)

	record := func(id, model string, tokens int) {
		t.Helper()
		require.NoError(t, quota.RecordUsage(ctx, AIUsageRecord{
			WorkspaceID: id, Model: model, Operation: "translate", TotalTokens: tokens,
		}))
	}
	record("ws-a", "model-a", 10)
	record("ws-b", "model-b", 20)
	for key, model := range map[string]string{"ws-b": "legacy-a", "bee": "legacy-b"} {
		_, err := db.ExecContext(ctx, `INSERT INTO ai_usage (workspace_slug, project_id, model, total_tokens) VALUES ($1, '', $2, 1)`, key, model)
		require.NoError(t, err)
	}

	models := func(wsID string) []string {
		t.Helper()
		usage, err := quota.GetUsageByModel(ctx, wsID, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
		require.NoError(t, err)
		var out []string
		for _, u := range usage {
			out = append(out, u.Model)
		}
		return out
	}
	assert.ElementsMatch(t, []string{"model-a", "legacy-a"}, models("ws-a"))
	assert.ElementsMatch(t, []string{"model-b", "legacy-b"}, models("ws-b"),
		"workspace A's slug spells B's id, and A's rows stay A's")
}
