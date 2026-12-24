package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const memoryList = "/api/v1/test/translation-memory?source_locale=en&target_locale=nb"

// TestMemoryReads_ProjectOutsideTheWorkspace: a project_id that names a
// project of another workspace is answered 404, with or without a stream.
func TestMemoryReads_ProjectOutsideTheWorkspace(t *testing.T) {
	s, token, _, entry := promotedEntry(t)
	addWorkspaceWithOwner(t, s, "ws-b", "wsb", "user-b", "b@example.com")
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), &platstore.Project{
		ID: "p-other", Name: "Other", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "ws-b",
	}))

	for _, q := range []string{"&project_id=p-other", "&project_id=p-other&stream=feature"} {
		rec := memoryReq(t, s, http.MethodGet, memoryList+q, token, "")
		assert.Equal(t, http.StatusNotFound, rec.Code, q+": "+rec.Body.String())
		assertOnlyRefusal(t, rec.Body.Bytes(), entry.ID)
	}
}

// assertOnlyRefusal checks that body is one error object and carries no
// memory entry: nothing was written after the refusal.
func assertOnlyRefusal(t *testing.T, body []byte, entryID string) {
	t.Helper()
	assert.NotContains(t, string(body), entryID)
	assert.NotContains(t, string(body), `"entries"`)
	dec := json.NewDecoder(bytes.NewReader(body))
	var refusal map[string]any
	require.NoError(t, dec.Decode(&refusal), string(body))
	assert.Contains(t, refusal, "error")
	assert.False(t, dec.More(), "more than one JSON value in the response: %s", body)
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
	s, ownerToken, _, entry := promotedEntry(t)
	ctx := t.Context()

	memberToken := addWorkspaceMember(t, s, "member-mem", "member-mem@example.com", platauth.RoleMember)
	require.NoError(t, s.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: "test-ws", SubjectType: platauth.DenySubjectUser, SubjectID: "member-mem",
		DeniedPerms: platauth.PermViewContent,
	}, nil))
	for _, path := range []string{memoryList, "/api/v1/test/translation-memory/count"} {
		rec := memoryReq(t, s, http.MethodGet, path, memberToken, "")
		assert.Equal(t, http.StatusForbidden, rec.Code, path)
		assertOnlyRefusal(t, rec.Body.Bytes(), entry.ID)
	}

	require.NoError(t, s.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: "test-ws", SubjectType: platauth.DenySubjectUser, SubjectID: "test-user",
		ProjectID: "p-mem", DeniedPerms: platauth.PermViewContent,
	}, nil))
	rec := memoryReq(t, s, http.MethodGet, memoryList+"&project_id=p-mem", ownerToken, "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assertOnlyRefusal(t, rec.Body.Bytes(), entry.ID)
	assert.Equal(t, http.StatusOK, do(t, s, http.MethodGet, memoryList, ownerToken, ""))
}

// TestMemoryReads_LeaveOutProjectsTheCallerMayNotView: the unfiltered list
// and the count leave out the entries of a project the caller is denied
// viewing, and keep them for a caller who may view it.
func TestMemoryReads_LeaveOutProjectsTheCallerMayNotView(t *testing.T) {
	s, ownerToken, _, entry := promotedEntry(t)
	ctx := t.Context()
	memberToken := addWorkspaceMember(t, s, "member-deny", "member-deny@example.com", platauth.RoleMember)
	require.NoError(t, s.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: "test-ws", SubjectType: platauth.DenySubjectUser, SubjectID: "member-deny",
		ProjectID: "p-mem", DeniedPerms: platauth.PermViewContent,
	}, nil))

	count := func(token string) int {
		t.Helper()
		rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/translation-memory/count", token, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out map[string]int
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out["count"]
	}
	rec := memoryReq(t, s, http.MethodGet, memoryList, memberToken, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), entry.ID, "a denied project's entry is left out")
	var page MemorySearchResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	assert.Zero(t, page.TotalCount)

	rec = memoryReq(t, s, http.MethodGet, memoryList, ownerToken, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), entry.ID, "the owner may view the project")
	assert.Zero(t, count(memberToken))
	assert.Equal(t, 1, count(ownerToken))
}

// TestMemoryReads_KeepOnlyProjectsTheCallerMayView: the whole-memory list and
// count keep the entries of no project and of the active projects the caller
// may view. The entries of an archived project, of a deleted project and of a
// project id from another workspace are left out.
func TestMemoryReads_KeepOnlyProjectsTheCallerMayView(t *testing.T) {
	s, ownerToken, _, entry := promotedEntry(t)
	ctx := t.Context()
	memberToken := addWorkspaceMember(t, s, "member-view", "member-view@example.com", platauth.RoleMember)
	addWorkspaceWithOwner(t, s, "ws-far", "far", "user-far", "far@example.com")
	for _, p := range []*platstore.Project{
		{ID: "p-archived", Name: "Archived", WorkspaceID: "test-ws", DefaultSourceLanguage: "en"},
		{ID: "p-deleted", Name: "Deleted", WorkspaceID: "test-ws", DefaultSourceLanguage: "en"},
		{ID: "p-far", Name: "Far", WorkspaceID: "ws-far", DefaultSourceLanguage: "en"},
	} {
		require.NoError(t, s.ContentStore.CreateProject(ctx, p))
	}
	tm, err := s.wsStores.getMemory(ctx, "test")
	require.NoError(t, err)
	hidden := []string{"m-archived", "m-deleted", "m-far"}
	for i, pid := range []string{"p-archived", "p-deleted", "p-far"} {
		require.NoError(t, tm.Add(ctx, memory.Entry{
			ID: hidden[i], ProjectID: pid, HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{
				"en": {{Text: &model.TextRun{Text: "Hidden " + pid}}},
				"nb": {{Text: &model.TextRun{Text: "Skjult " + pid}}},
			},
		}))
	}
	require.NoError(t, s.ContentStore.ArchiveProject(ctx, "p-archived"))
	require.NoError(t, s.ContentStore.DeleteProject(ctx, "p-deleted"))

	count := func(token string) int {
		t.Helper()
		rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/translation-memory/count", token, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out map[string]int
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out["count"]
	}
	for _, token := range []string{memberToken, ownerToken} {
		rec := memoryReq(t, s, http.MethodGet, memoryList, token, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		for _, id := range hidden {
			assert.NotContains(t, rec.Body.String(), id)
		}
		assert.Contains(t, rec.Body.String(), entry.ID, "an active project the caller may view is kept")
		assert.Equal(t, 1, count(token))
	}
}
