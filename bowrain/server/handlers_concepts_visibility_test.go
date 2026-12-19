package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// conceptVisibilityFixture is the test workspace with two projects, a member
// denied viewing one of them, and three concepts: one of the whole workspace,
// one limited to the project the member may view, and one limited to the
// project the member may not view.
func conceptVisibilityFixture(t *testing.T) (*Server, string, string) {
	t.Helper()
	s, ownerToken := newTestServer(t)
	ctx := t.Context()
	ks, err := knowledge.NewPostgresKnowledgeStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	s.KnowledgeStore = ks
	for _, p := range []*platstore.Project{
		{ID: "p-open", Name: "Open", WorkspaceID: "test-ws", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		{ID: "p-hidden", Name: "Hidden", WorkspaceID: "test-ws", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
	} {
		require.NoError(t, s.ContentStore.CreateProject(ctx, p))
	}
	memberToken := addWorkspaceMember(t, s, "member-cv", "member-cv@example.com", platauth.RoleMember)
	require.NoError(t, s.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: "test-ws", SubjectType: platauth.DenySubjectUser, SubjectID: "member-cv",
		ProjectID: "p-hidden", DeniedPerms: platauth.PermViewContent,
	}))
	tb, err := s.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	add := func(cid, text string, projects ...string) {
		cp := termtypes.Concept{ID: cid, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: model.TermPreferred}}}
		termscope.Limit(&cp, projects...)
		require.NoError(t, tb.AddConcept(ctx, cp))
	}
	add("c-all", "dashboard")
	add("c-open", "flowgraph", "p-open")
	add("c-hidden", "workbench", "p-hidden")
	require.NoError(t, tb.AddRelation(ctx, termtypes.ConceptRelation{ID: "r-1", SourceID: "c-open", TargetID: "c-hidden", RelationType: graph.LabelRelated}))
	return s, ownerToken, memberToken
}

// A concept limited to projects the caller may not view is absent from the
// list and the export, and each read of it answers 404. The caller who may
// view the project reads it.
func TestConcepts_HiddenFromACallerDeniedItsProjects(t *testing.T) {
	s, ownerToken, memberToken := conceptVisibilityFixture(t)

	rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts", memberToken, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "c-hidden")
	var page TermSearchResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	assert.Equal(t, 2, page.TotalCount)

	rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts/export/json", memberToken, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "c-hidden")

	for _, path := range []string{"", "/story", "/relations", "/blast-radius", "/observations", "/comments"} {
		rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts/c-hidden"+path, memberToken, "")
		assert.Equal(t, http.StatusNotFound, rec.Code, path+": "+rec.Body.String())
		dec := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
		var body map[string]any
		require.NoError(t, dec.Decode(&body), path)
		assert.Contains(t, body, "error", path)
		assert.False(t, dec.More(), "%s: the body is the refusal alone", path)
	}
	rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts/c-open/relations", memberToken, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "c-hidden", "a relation to a hidden concept is hidden")

	for _, cid := range []string{"c-all", "c-open"} {
		for _, path := range []string{"", "/story", "/relations", "/blast-radius", "/observations", "/comments"} {
			rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts/"+cid+path, memberToken, "")
			assert.Equal(t, http.StatusOK, rec.Code, cid+path+": "+rec.Body.String())
		}
	}
	assert.Equal(t, http.StatusOK, do(t, s, http.MethodGet, "/api/v1/test/concepts/c-hidden", ownerToken, ""))
	rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts", ownerToken, "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "c-hidden")
}

// The project and project_id parameters of the list name a project of the
// workspace that the caller may view.
func TestConcepts_ListProjectParameterIsChecked(t *testing.T) {
	s, _, memberToken := conceptVisibilityFixture(t)
	addWorkspaceWithOwner(t, s, "ws-far", "far", "user-far", "far@example.com")
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), &platstore.Project{
		ID: "p-far", Name: "Far", WorkspaceID: "ws-far", DefaultSourceLanguage: "en",
	}))
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"?project=p-hidden", http.StatusForbidden},
		{"?project=p-far", http.StatusNotFound},
		{"?project_id=p-hidden&stream=feature", http.StatusForbidden},
		{"?project_id=p-far&stream=feature", http.StatusNotFound},
		{"?project=p-open", http.StatusOK},
	} {
		assert.Equal(t, tc.want, do(t, s, http.MethodGet, "/api/v1/test/concepts"+tc.query, memberToken, ""), tc.query)
	}
}
