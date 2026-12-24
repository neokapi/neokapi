package termslog_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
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

	for _, wsID := range []string{"ws-a", "ws-b"} {
		got, err := cs.LedgerReadsOn(db).WorkspaceProjects(ctx, wsID)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, projects[got[0].ID].ws, wsID)
	}

	write := func(wsID, conceptID string) {
		t.Helper()
		opened, err := sqlterms.NewPostgresStoreFromDB(db, storekeytest.Of(t, db, wsID))
		require.NoError(t, err)
		tb := opened.WithRecorder(&termslog.Log{WorkspaceID: wsID, Content: cs, Principals: principalsFor(rolePermissions, workspacePermissions)})
		require.NoError(t, tb.AddConcept(ctx, concept(conceptID, conceptID)))
	}
	write("ws-a", "c-of-a")
	write("ws-b", "c-of-b")

	assert.Equal(t, map[string]string{"c-of-a": "c-of-a"}, folded(t, cs, "p-a", keyA))
	assert.Equal(t, map[string]string{"c-of-b": "c-of-b"}, folded(t, cs, "p-b", keyB))
}
