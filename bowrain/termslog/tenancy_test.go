package termslog_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
)

// Two workspaces where one's slug spells the other's id: workspace "ws-a" has
// the slug "ws-b", and workspace "ws-b" has the slug "bee". Each terms store
// records into its own workspace's projects only.
func TestRecordTerms_ASlugThatSpellsAnotherWorkspacesIDReachesOnlyItsOwn(t *testing.T) {
	ctx := managerCtx(t)
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	as, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	require.NoError(t, as.CreateWorkspace(ctx, &platauth.Workspace{ID: "ws-a", Name: "A", Slug: "ws-b", Type: platauth.WorkspaceTypeTeam}))
	require.NoError(t, as.CreateWorkspace(ctx, &platauth.Workspace{ID: "ws-b", Name: "B", Slug: "bee", Type: platauth.WorkspaceTypeTeam}))
	projects := map[string]struct {
		ws  string
		key workspace.ProjectKey
	}{
		"p-a": {"ws-a", keyA},
		"p-b": {"ws-b", keyB},
	}
	for id, p := range projects {
		require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
			ID: id, Name: id, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
			WorkspaceID: p.ws, Properties: map[string]string{},
		}))
		_, err := cs.BindContextKey(ctx, id, string(p.key))
		require.NoError(t, err)
	}

	resolved, err := termslog.ResolveWorkspace(ctx, as, "ws-b")
	require.NoError(t, err)
	assert.Equal(t, "ws-a", resolved, "the slug names the workspace that owns it")
	resolved, err = termslog.ResolveWorkspace(ctx, as, "bee")
	require.NoError(t, err)
	assert.Equal(t, "ws-b", resolved)
	_, err = termslog.ResolveWorkspace(ctx, as, "ws-a")
	require.Error(t, err, "an id is no key for a workspace that has a slug")

	for _, wsID := range []string{"ws-a", "ws-b"} {
		got, err := cs.LedgerReadsOn(db).WorkspaceProjects(ctx, wsID)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, projects[got[0].ID].ws, wsID)
	}

	write := func(key, conceptID string) {
		t.Helper()
		wsID, err := termslog.ResolveWorkspace(ctx, as, key)
		require.NoError(t, err)
		opened, err := sqlterms.NewPostgresStoreFromDB(db, key)
		require.NoError(t, err)
		tb := opened.WithRecorder(&termslog.Log{WorkspaceID: wsID, Content: cs, Permissions: rolePermissions, WorkspacePermissions: workspacePermissions, Principals: principalsFor(rolePermissions, workspacePermissions)})
		require.NoError(t, tb.AddConcept(ctx, concept(conceptID, conceptID)))
	}
	write("ws-b", "c-of-a")
	write("bee", "c-of-b")

	assert.Equal(t, map[string]string{"c-of-a": "c-of-a"}, folded(t, cs, "p-a", keyA))
	assert.Equal(t, map[string]string{"c-of-b": "c-of-b"}, folded(t, cs, "p-b", keyB))
}
