package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A recipe change is marked applied only through the project that holds it.
// Named through the caller's own project, another workspace's change is 404
// and stays pending.
func TestMarkRecipeChangeApplied_OnlyThroughItsProject(t *testing.T) {
	srv, ownerJWT, wsSlug, _, pidA := newProjectMembersTestServer(t)
	ctx := t.Context()
	pg := srv.ContentStore.(*bstore.PostgresStore)
	srv.RecipeChangeStore = pg

	otherWS := &platauth.Workspace{Name: "Other", Slug: "other-recipe-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, otherWS))
	projB := mustCreateProject(t, srv, "Other project", otherWS.ID)

	propose := func(wsID, projectID string) string {
		raw, err := json.Marshal("acme")
		require.NoError(t, err)
		require.NoError(t, pg.ProposeRecipeChange(ctx, &bstore.PendingRecipeChange{
			WorkspaceID: wsID, ProjectID: projectID, Path: "defaults.coordinates.brand", Value: raw, CreatedBy: "someone",
		}))
		pending, err := pg.PendingRecipeChanges(ctx, projectID)
		require.NoError(t, err)
		require.Len(t, pending, 1)
		return pending[0].ID
	}
	changeB := propose(otherWS.ID, projB.ID)

	mark := func(changeID string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/projects/"+pidA+"/recipe-changes/"+changeID+"/applied", nil)
		req.Header.Set("Authorization", "Bearer "+ownerJWT)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec.Code
	}

	assert.Equal(t, http.StatusNotFound, mark(changeB))
	pendingB, err := pg.PendingRecipeChanges(ctx, projB.ID)
	require.NoError(t, err)
	assert.Len(t, pendingB, 1, "the other workspace's change is still pending")

	projA, err := srv.ContentStore.GetProject(ctx, pidA)
	require.NoError(t, err)
	changeA := propose(projA.WorkspaceID, pidA)
	assert.Equal(t, http.StatusNoContent, mark(changeA))
	assert.Equal(t, http.StatusNoContent, mark(changeA), "a retried pull converges")
}
