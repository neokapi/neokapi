package server

import (
	"net/http"
	"testing"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const memoryList = "/api/v1/test/translation-memory?source_locale=en&target_locale=nb"

// TestMemoryReads_ProjectOutsideTheWorkspace: a project_id that names a
// project of another workspace is answered 404, with or without a stream.
func TestMemoryReads_ProjectOutsideTheWorkspace(t *testing.T) {
	s, token, _, _ := promotedEntry(t)
	addWorkspaceWithOwner(t, s, "ws-b", "wsb", "user-b", "b@example.com")
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), &platstore.Project{
		ID: "p-other", Name: "Other", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "ws-b",
	}))

	for _, q := range []string{"&project_id=p-other", "&project_id=p-other&stream=feature"} {
		rec := memoryReq(t, s, http.MethodGet, memoryList+q, token, "")
		assert.Equal(t, http.StatusNotFound, rec.Code, q+": "+rec.Body.String())
	}
}

// TestMemoryReads_SameWorkspaceStillWorks: the workspace's own project
// filters the list.
func TestMemoryReads_SameWorkspaceStillWorks(t *testing.T) {
	s, token, _, entry := promotedEntry(t)

	for _, q := range []string{"", "&project_id=p-mem"} {
		rec := memoryReq(t, s, http.MethodGet, memoryList+q, token, "")
		require.Equal(t, http.StatusOK, rec.Code, q+": "+rec.Body.String())
		assert.Contains(t, rec.Body.String(), entry.ID, q)
	}
	assert.Equal(t, http.StatusOK, do(t, s, http.MethodGet, "/api/v1/test/translation-memory/count", token, ""))
}

// TestMemoryReads_NeedViewPermission: reading the content memory needs view
// permission on the workspace, and narrowing it to a project needs view
// permission on that project.
func TestMemoryReads_NeedViewPermission(t *testing.T) {
	s, ownerToken, _, _ := promotedEntry(t)
	ctx := t.Context()

	memberToken := addWorkspaceMember(t, s, "member-mem", "member-mem@example.com", platauth.RoleMember)
	require.NoError(t, s.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: "test-ws", SubjectType: platauth.DenySubjectUser, SubjectID: "member-mem",
		DeniedPerms: platauth.PermViewContent,
	}))
	assert.Equal(t, http.StatusForbidden, do(t, s, http.MethodGet, memoryList, memberToken, ""))
	assert.Equal(t, http.StatusForbidden, do(t, s, http.MethodGet, "/api/v1/test/translation-memory/count", memberToken, ""))

	require.NoError(t, s.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: "test-ws", SubjectType: platauth.DenySubjectUser, SubjectID: "test-user",
		ProjectID: "p-mem", DeniedPerms: platauth.PermViewContent,
	}))
	assert.Equal(t, http.StatusForbidden, do(t, s, http.MethodGet, memoryList+"&project_id=p-mem", ownerToken, ""))
	assert.Equal(t, http.StatusOK, do(t, s, http.MethodGet, memoryList, ownerToken, ""))
}
