package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
)

// conceptScopeEnv is a workspace whose terms store records no log, with two
// projects and a member who manages terms in project A only.
type conceptScopeEnv struct {
	s       *Server
	owner   string
	manager string
	a, b    string
	tb      terms.Store
}

func newConceptScopeEnv(t *testing.T) conceptScopeEnv {
	t.Helper()
	s, owner := newTestServer(t)
	cs, ok := s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	require.NoError(t, s.AuthStore.SeedDefaultRoleTemplates(t.Context(), "test-ws"))
	env := conceptScopeEnv{s: s, owner: owner, a: "cw-a", b: "cw-b"}
	boundProject(t, cs, env.a, "")
	boundProject(t, cs, env.b, "")
	env.manager = memberToken(t, s, "cw-manager", platauth.RoleMember)
	grantProjectRole(t, s, "test-ws", env.a, "cw-manager", "project-admin", nil)
	tb, err := s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	env.tb = tb
	return env
}

// concept stores a concept limited to the projects named (none: the whole
// workspace).
func (env conceptScopeEnv) concept(t *testing.T, id string, projects ...string) {
	t.Helper()
	cp := termtypes.Concept{ID: id, Definition: "original", Terms: []termtypes.Term{{Text: id, Locale: "en", Status: model.TermApproved}}}
	termscope.Limit(&cp, projects...)
	require.NoError(t, env.tb.AddConcept(t.Context(), cp))
}

func (env conceptScopeEnv) update(t *testing.T, bearer, id string) int {
	t.Helper()
	got := serve(t, env.s, http.MethodGet, "/api/v1/test/concepts/"+id, env.owner, nil)
	require.Equal(t, http.StatusOK, got.Code, got.Body.String())
	var info ConceptInfoResponse
	require.NoError(t, json.Unmarshal(got.Body.Bytes(), &info))
	rec := serve(t, env.s, http.MethodPut, "/api/v1/test/concepts/"+id, bearer, UpdateConceptRequest{
		Definition:   "edited",
		Terms:        []TermInfoResponse{{Text: id, Locale: "en", Status: string(model.TermApproved)}},
		BaseRevision: info.Revision,
	})
	return rec.Code
}

func (env conceptScopeEnv) definition(t *testing.T, id string) string {
	t.Helper()
	cp, ok, err := env.tb.GetConcept(t.Context(), id)
	require.NoError(t, err)
	require.True(t, ok)
	return cp.Definition
}

// A member who manages terms in project A edits a concept limited to A, and
// may not edit one that also applies, or only applies, in project B.
func TestConceptWrites_UnrecordedStoreJudgesEveryProject(t *testing.T) {
	env := newConceptScopeEnv(t)
	env.concept(t, "c-a", env.a)
	env.concept(t, "c-b", env.b)
	env.concept(t, "c-ab", env.a, env.b)
	env.concept(t, "c-ws")

	assert.Equal(t, http.StatusNoContent, env.update(t, env.manager, "c-a"))
	assert.Equal(t, "edited", env.definition(t, "c-a"))
	for _, id := range []string{"c-b", "c-ab", "c-ws"} {
		assert.Equal(t, http.StatusForbidden, env.update(t, env.manager, id), id)
		assert.Equal(t, "original", env.definition(t, id), id)
	}
	assert.Equal(t, http.StatusNoContent, env.update(t, env.owner, "c-ab"))
}

// Widening a concept changes where it applies, so it needs manage_terms in
// every project of the workspace.
func TestConceptWrites_UnrecordedWidenNeedsEveryProject(t *testing.T) {
	env := newConceptScopeEnv(t)
	env.concept(t, "c-a", env.a)

	rec := serve(t, env.s, http.MethodPost, "/api/v1/test/concepts/c-a/widen", env.manager, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	cp, _, err := env.tb.GetConcept(t.Context(), "c-a")
	require.NoError(t, err)
	assert.Equal(t, []string{env.a}, termscope.Projects(cp))

	rec = serve(t, env.s, http.MethodPost, "/api/v1/test/concepts/c-a/widen", env.owner, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Relating two concepts changes both, so it needs manage_terms where each
// applies.
func TestConceptWrites_UnrecordedRelationsJudgeBothConcepts(t *testing.T) {
	env := newConceptScopeEnv(t)
	env.concept(t, "c-a1", env.a)
	env.concept(t, "c-a2", env.a)
	env.concept(t, "c-b1", env.b)
	env.concept(t, "c-b2", env.b)
	relate := func(bearer, source, target string) int {
		return serve(t, env.s, http.MethodPost, "/api/v1/test/concepts/"+source+"/relations", bearer,
			AddConceptRelationRequest{TargetID: target, RelationType: graph.LabelRelated}).Code
	}
	assert.Equal(t, http.StatusCreated, relate(env.manager, "c-a1", "c-a2"))
	assert.Equal(t, http.StatusForbidden, relate(env.manager, "c-b1", "c-b2"))
	// Concepts that share no project have no project to relate them in.
	assert.Equal(t, http.StatusConflict, relate(env.owner, "c-a1", "c-b1"))

	require.NoError(t, env.tb.AddRelation(t.Context(), termtypes.ConceptRelation{ID: "r-b", SourceID: "c-b1", TargetID: "c-b2", RelationType: graph.LabelRelated}))
	rec := serve(t, env.s, http.MethodDelete, "/api/v1/test/concepts/c-b1/relations/r-b", env.manager, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rels, err := env.tb.RelationsOf(t.Context(), "c-b1", nil)
	require.NoError(t, err)
	assert.Len(t, rels, 1)
}

// A relation is removed through the concept it joins: naming another
// concept finds no such relation.
func TestConceptWrites_RelationBelongsToTheNamedConcept(t *testing.T) {
	env := newConceptScopeEnv(t)
	env.concept(t, "c-1")
	env.concept(t, "c-2")
	env.concept(t, "c-3")
	require.NoError(t, env.tb.AddRelation(t.Context(), termtypes.ConceptRelation{ID: "r-12", SourceID: "c-1", TargetID: "c-2", RelationType: graph.LabelRelated}))

	rec := serve(t, env.s, http.MethodDelete, "/api/v1/test/concepts/c-3/relations/r-12", env.owner, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	rels, err := env.tb.RelationsOf(t.Context(), "c-1", nil)
	require.NoError(t, err)
	assert.Len(t, rels, 1)

	rec = serve(t, env.s, http.MethodDelete, "/api/v1/test/concepts/c-2/relations/r-12", env.owner, nil)
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
}

// A write that names a concept the caller may not view answers 404, as a
// read of it does, whatever the caller may manage.
func TestConceptWrites_HiddenConceptIsNotFound(t *testing.T) {
	s, ownerToken, memberToken := conceptVisibilityFixture(t)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPut, "/api/v1/test/concepts/c-hidden", UpdateConceptRequest{Definition: "edited", BaseRevision: "x"}},
		{http.MethodPost, "/api/v1/test/concepts/c-hidden/widen", nil},
		{http.MethodPost, "/api/v1/test/concepts/c-hidden/relations", AddConceptRelationRequest{TargetID: "c-all", RelationType: graph.LabelRelated}},
		{http.MethodPost, "/api/v1/test/concepts/c-all/relations", AddConceptRelationRequest{TargetID: "c-hidden", RelationType: graph.LabelRelated}},
		{http.MethodDelete, "/api/v1/test/concepts/c-open/relations/r-1", nil},
	} {
		rec := serve(t, s, tc.method, tc.path, memberToken, tc.body)
		assert.Equal(t, http.StatusNotFound, rec.Code, tc.method+" "+tc.path+": "+rec.Body.String())
	}
	rec := serve(t, s, http.MethodDelete, "/api/v1/test/concepts/c-open/relations/r-1", ownerToken, nil)
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
}

// A concept the caller may not view and one that does not exist answer the
// same 404 on every write, as source and as target.
func TestConceptWrites_HiddenAndMissingAnswerAlike(t *testing.T) {
	s, _, memberToken := conceptVisibilityFixture(t)
	answer := func(method, path string, body any, id string) (int, string) {
		rec := serve(t, s, method, path, memberToken, body)
		return rec.Code, strings.ReplaceAll(rec.Body.String(), id, "<id>")
	}
	relate := func(target string) AddConceptRelationRequest {
		return AddConceptRelationRequest{TargetID: target, RelationType: graph.LabelRelated}
	}
	for _, tc := range []struct {
		name   string
		method string
		path   func(id string) string
		body   func(id string) any
	}{
		{"update", http.MethodPut, func(id string) string { return "/api/v1/test/concepts/" + id },
			func(string) any { return UpdateConceptRequest{Definition: "edited", BaseRevision: "x"} }},
		{"widen", http.MethodPost, func(id string) string { return "/api/v1/test/concepts/" + id + "/widen" },
			func(string) any { return nil }},
		{"relate as source", http.MethodPost, func(id string) string { return "/api/v1/test/concepts/" + id + "/relations" },
			func(string) any { return relate("c-all") }},
		{"relate as target", http.MethodPost, func(string) string { return "/api/v1/test/concepts/c-all/relations" },
			func(id string) any { return relate(id) }},
		{"unrelate", http.MethodDelete, func(id string) string { return "/api/v1/test/concepts/" + id + "/relations/r-1" },
			func(string) any { return nil }},
	} {
		hiddenCode, hiddenBody := answer(tc.method, tc.path("c-hidden"), tc.body("c-hidden"), "c-hidden")
		missingCode, missingBody := answer(tc.method, tc.path("c-made-up"), tc.body("c-made-up"), "c-made-up")
		assert.Equal(t, http.StatusNotFound, hiddenCode, tc.name+": "+hiddenBody)
		assert.Equal(t, http.StatusNotFound, missingCode, tc.name+": "+missingBody)
		assert.Equal(t, missingBody, hiddenBody, tc.name)
	}
}
