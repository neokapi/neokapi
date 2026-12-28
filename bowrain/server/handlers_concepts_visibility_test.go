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
	"github.com/neokapi/neokapi/core/passage"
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
	}, nil))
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
	for query, want := range map[string]int{"": http.StatusOK, "?project=p-open": http.StatusOK, "?project=p-hidden": http.StatusNotFound} {
		rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts/relations"+query, memberToken, "")
		require.Equal(t, want, rec.Code, query+": "+rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "c-hidden", "a relation to a hidden concept is hidden in the list of all")
	}
	rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts/relations", ownerToken, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "c-hidden")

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
		{"?project=p-hidden", http.StatusNotFound},
		{"?project=p-far", http.StatusNotFound},
		{"?project_id=p-hidden&stream=feature", http.StatusNotFound},
		{"?project_id=p-far&stream=feature", http.StatusNotFound},
		{"?project=p-open", http.StatusOK},
	} {
		assert.Equal(t, tc.want, do(t, s, http.MethodGet, "/api/v1/test/concepts"+tc.query, memberToken, ""), tc.query)
	}
}

// deleteThroughChangeSet deletes a concept the way the workspace does: an
// approved change-set with a concept.delete op, merged by the knowledge
// engine, which records the deletion's revision.
func deleteThroughChangeSet(t *testing.T, s *Server, cid string) {
	t.Helper()
	ctx := t.Context()
	tb, err := s.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	ks := s.KnowledgeStore
	cs := &knowledge.ChangeSet{ID: "cs-del-" + cid, WorkspaceID: "test-ws", Name: "Retire " + cid, CreatedBy: "test-user"}
	require.NoError(t, ks.CreateChangeSet(ctx, cs))
	payload, err := json.Marshal(knowledge.ConceptDeletePayload{ConceptID: cid})
	require.NoError(t, err)
	op := knowledge.ChangeSetOp{WorkspaceID: "test-ws", ChangesetID: cs.ID, Op: knowledge.OpConceptDelete, Payload: payload}
	require.NoError(t, knowledge.PinDeleteRevision(ctx, tb, &op))
	require.NoError(t, ks.AppendOp(ctx, &op))
	require.NoError(t, ks.SetChangeSetStatus(ctx, "test-ws", cs.ID, knowledge.ChangeSetInReview))
	require.NoError(t, ks.SetChangeSetStatus(ctx, "test-ws", cs.ID, knowledge.ChangeSetApproved))
	require.NoError(t, ks.AddReview(ctx, &knowledge.ChangeSetReview{
		WorkspaceID: "test-ws", ChangesetID: cs.ID, Reviewer: "reviewer", Verdict: knowledge.VerdictApprove,
	}))
	loaded, err := ks.GetChangeSet(ctx, "test-ws", cs.ID)
	require.NoError(t, err)
	_, err = knowledge.NewEngine(nil, tb, ks).MergeChangeSet(ctx, "test-ws", ks, *loaded)
	require.NoError(t, err)
	_, ok, err := tb.GetConcept(ctx, cid)
	require.NoError(t, err)
	require.False(t, ok, "the concept is deleted")
}

// A deleted concept keeps the project scope it had: its story, observations
// and comments answer 404 to a caller who may view none of its projects, and
// stay readable to the owner. A deleted concept of the whole workspace stays
// readable to the member.
func TestConcepts_DeletedConceptKeepsItsScope(t *testing.T) {
	s, ownerToken, memberToken := conceptVisibilityFixture(t)
	ctx := t.Context()
	for _, cid := range []string{"c-hidden", "c-all"} {
		require.NoError(t, s.KnowledgeStore.AddComment(ctx, &knowledge.Comment{
			WorkspaceID: "test-ws", ConceptID: cid, Body: "note on " + cid, Author: "test-user",
		}))
		require.NoError(t, s.KnowledgeStore.AddObservation(ctx, &knowledge.Observation{
			WorkspaceID: "test-ws", ConceptID: cid, Kind: knowledge.ObservationCustomer, Quote: "seen", Source: "support",
		}))
		deleteThroughChangeSet(t, s, cid)
	}

	for _, path := range []string{"/story", "/observations", "/comments"} {
		rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts/c-hidden"+path, memberToken, "")
		assert.Equal(t, http.StatusNotFound, rec.Code, "member "+path+": "+rec.Body.String())

		rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts/c-hidden"+path, ownerToken, "")
		assert.Equal(t, http.StatusOK, rec.Code, "owner "+path+": "+rec.Body.String())
		assert.Contains(t, rec.Body.String(), "c-hidden", "owner "+path)

		rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts/c-all"+path, memberToken, "")
		assert.Equal(t, http.StatusOK, rec.Code, "member, whole-workspace concept "+path+": "+rec.Body.String())
	}
}

// A change names the concepts it acts on and the places it affects, except
// those of a project the reader may not view. One that acts on a concept they
// may not read is not found.
func TestGetChangeSet_NamesNothingOfAHiddenProject(t *testing.T) {
	s, ownerToken, memberToken := conceptVisibilityFixture(t)
	ctx := t.Context()
	change := func(ops map[knowledge.OpType]string) *knowledge.ChangeSet {
		cs := &knowledge.ChangeSet{WorkspaceID: "test-ws", Name: "Sweep", CreatedBy: "member-cv"}
		require.NoError(t, s.KnowledgeStore.CreateChangeSet(ctx, cs))
		for op, payload := range ops {
			require.NoError(t, s.KnowledgeStore.AppendOp(ctx, &knowledge.ChangeSetOp{
				WorkspaceID: "test-ws", ChangesetID: cs.ID, Op: op, Payload: json.RawMessage(payload), CreatedBy: "member-cv",
			}))
		}
		return cs
	}
	cs := change(map[knowledge.OpType]string{
		knowledge.OpConceptDelete: `{"concept_id":"c-all"}`,
		knowledge.OpRelationAdd:   `{"relation":{"source_id":"c-open","target_id":"c-all","relation_type":"REPLACED_BY"}}`,
	})
	hidden := change(map[knowledge.OpType]string{
		knowledge.OpConceptDelete: `{"concept_id":"c-gone"}`,
		knowledge.OpLogRelease:    `{"project_id":"p-hidden","changes":[{"kind":"do_not_translate","id":"c-hidden"},{"kind":"term","id":"c-shared","text":"named by the push"}]}`,
	})
	released := change(map[knowledge.OpType]string{
		knowledge.OpLogRelease: `{"project_id":"p-open","changes":[{"kind":"replaced_by","id":"r-1","before":"{\"source\":\"c-open\",\"target\":\"c-all\"}"}]}`,
	})
	place := func(project string) knowledge.AffectedPlace {
		return knowledge.AffectedPlace{
			ProjectID: project, ProjectName: project, Stream: "main", NewViolations: 1,
			Place: passage.At(project+".md", "b1", model.Variant("fr")),
		}
	}
	require.NoError(t, s.KnowledgeStore.SetChangeSetImpact(ctx, "test-ws", cs.ID, &knowledge.ImpactSummary{
		AffectedBlocks: 2, Places: []knowledge.AffectedPlace{place("p-open"), place("p-hidden")},
	}))

	read := func(id, token string) ChangeSetDetailResponse {
		rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/changesets/"+id, token, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var got ChangeSetDetailResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		return got
	}
	for token, places := range map[string][]knowledge.AffectedPlace{
		ownerToken: {place("p-open"), place("p-hidden")}, memberToken: {place("p-open")},
	} {
		got := read(cs.ID, token)
		assert.Equal(t, map[string]string{"c-all": "dashboard", "c-open": "flowgraph"}, got.ConceptNames)
		assert.Equal(t, places, got.Affected)
		assert.Equal(t, map[string]string{"c-all": "dashboard", "c-open": "flowgraph"}, read(released.ID, token).ConceptNames, "the terms of a replacement a push removes")
	}
	assert.Equal(t, map[string]string{"c-hidden": "workbench"}, read(hidden.ID, ownerToken).ConceptNames, "a concept that is gone has no name")
	rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/changesets/"+hidden.ID, memberToken, "")
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/changesets", memberToken, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), cs.ID)
	assert.NotContains(t, rec.Body.String(), hidden.ID)
	assert.NotContains(t, rec.Body.String(), "p-hidden")
}
