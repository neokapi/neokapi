package server

import (
	"net/http"
	"testing"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPilots_NeedManageTermsOnTheProject: starting or stopping a pilot binds
// a change-set to a project's stream, so it needs manage_terms on that
// project, which has to be a project of the workspace.
func TestPilots_NeedManageTermsOnTheProject(t *testing.T) {
	s, owner := newTestServer(t)
	ctx := t.Context()
	ks, err := knowledge.NewPostgresKnowledgeStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	s.KnowledgeStore = ks

	for _, p := range []struct{ id, ws string }{{"p-mine", "test-ws"}, {"p-closed", "test-ws"}, {"p-foreign", "ws-b"}} {
		if p.ws == "ws-b" {
			addWorkspaceWithOwner(t, s, "ws-b", "wsb", "user-b", "b@example.com")
		}
		require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
			ID: p.id, Name: p.id, DefaultSourceLanguage: "en",
			TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: p.ws,
		}))
	}
	admin := addWorkspaceMember(t, s, "admin-pilot", "admin-pilot@example.com", platauth.RoleAdmin)
	require.NoError(t, s.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: "test-ws", SubjectType: platauth.DenySubjectUser, SubjectID: "admin-pilot",
		ProjectID: "p-closed", DeniedPerms: platauth.PermManageTerms,
	}, nil))

	cs := &knowledge.ChangeSet{WorkspaceID: "test-ws", Name: "pilot", CreatedBy: "test-user"}
	require.NoError(t, ks.CreateChangeSet(ctx, cs))
	base := "/api/v1/test/changesets/" + cs.ID + "/pilots"
	start := func(token, project string) int {
		return do(t, s, http.MethodPost, base, token, `{"project_id":"`+project+`","stream":"feature"}`)
	}
	stop := func(token, project string) int {
		return do(t, s, http.MethodDelete, base+"/"+project+"/feature", token, "")
	}
	pilots := func() []string {
		ps, err := ks.ListPilots(ctx, "test-ws", cs.ID)
		require.NoError(t, err)
		var out []string
		for _, p := range ps {
			out = append(out, p.ProjectID)
		}
		return out
	}

	assert.Equal(t, http.StatusNotFound, start(owner, "p-foreign"))
	assert.Equal(t, http.StatusForbidden, start(admin, "p-closed"))
	assert.Empty(t, pilots())

	require.Equal(t, http.StatusCreated, start(owner, "p-closed"))
	assert.Equal(t, http.StatusForbidden, stop(admin, "p-closed"))
	assert.Equal(t, []string{"p-closed"}, pilots())

	require.Equal(t, http.StatusCreated, start(admin, "p-mine"))
	assert.Equal(t, http.StatusNoContent, stop(admin, "p-mine"))
	assert.Equal(t, http.StatusNoContent, stop(owner, "p-closed"))
	assert.Equal(t, http.StatusNotFound, stop(owner, "p-foreign"))
	assert.Empty(t, pilots())
}
