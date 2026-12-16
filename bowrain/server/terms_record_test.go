package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
)

// withPostgresTerms makes the server open its workspace terms stores on the
// test database, recorded in the projects' logs as production wires them.
func withPostgresTerms(t *testing.T, s *Server) *bstore.PostgresStore {
	t.Helper()
	cs, ok := s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	s.wsStores.termsFactory = nil
	s.wsStores.pgDB = cs.DB()
	s.wsStores.termsRecorder = s.termsRecorder(cs, cs.DB())
	return cs
}

// boundProject creates a project of the test workspace and binds its context
// to key, as a first push does. An empty key leaves it unbound.
func boundProject(t *testing.T, cs *bstore.PostgresStore, id string, key workspace.ProjectKey) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: id, Name: id, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}))
	if key != "" {
		_, err := cs.BindContextKey(ctx, id, string(key))
		require.NoError(t, err)
	}
}

// foldedTerms folds a project's log, as the server reads it, into the text of
// each concept's first term, by concept id.
func foldedTerms(t *testing.T, s *Server, projectID string) map[string]string {
	t.Helper()
	log, key, err := s.ProjectLog(t.Context(), projectID)
	require.NoError(t, err)
	concepts, err := projector.ConceptsAsOf(t.Context(), log, key, time.Time{})
	require.NoError(t, err)
	out := map[string]string{}
	for _, c := range concepts {
		out[c.ID] = c.Terms[0].Text
	}
	return out
}

// Every write the concept routes make to the workspace's terms is a terms.write
// in the log of each bound project it applies in: the log folds to what the
// store holds, a concept limited to one project reaches that project's log
// alone, and a project no push has bound holds no log to record in.
func TestTermsWrites_AreRecordedInTheProjectsLogs(t *testing.T) {
	s, token := newTestServer(t)
	cs := withPostgresTerms(t, s)
	boundProject(t, cs, "p-a", "prj_termsrecordaaaaaaaaaaaaaaaa")
	boundProject(t, cs, "p-b", "prj_termsrecordbbbbbbbbbbbbbbbb")
	boundProject(t, cs, "p-c", "")

	create := func(body string) venue.ConceptInfo {
		t.Helper()
		rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/concepts", token, body)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var info venue.ConceptInfo
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &info))
		return info
	}
	berth := create(`{"domain":"harbour","terms":[{"text":"berth","locale":"en","status":"approved"}]}`)
	quay := create(`{"project_id":"p-a","terms":[{"text":"quay","locale":"en","status":"approved"}]}`)

	assert.Equal(t, map[string]string{berth.ID: "berth", quay.ID: "quay"}, foldedTerms(t, s, "p-a"))
	assert.Equal(t, map[string]string{berth.ID: "berth"}, foldedTerms(t, s, "p-b"),
		"a concept limited to another project stays out of this project's log")

	// A person's edit, at the revision they read.
	rec := memoryReq(t, s, http.MethodPut, "/api/v1/test/concepts/"+berth.ID, token,
		fmt.Sprintf(`{"domain":"harbour","terms":[{"text":"mooring","locale":"en","status":"approved"}],"base_revision":%q}`, berth.Revision))
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, "mooring", foldedTerms(t, s, "p-a")[berth.ID])
	assert.Equal(t, "mooring", foldedTerms(t, s, "p-b")[berth.ID])

	// The quay concept widened to the whole workspace now reaches p-b.
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/concepts/"+quay.ID+"/widen", token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "quay", foldedTerms(t, s, "p-b")[quay.ID])

	// The folded log is the store, concept for concept.
	tb, err := s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	stored, err := tb.Concepts(t.Context())
	require.NoError(t, err)
	want := map[string]string{}
	for _, c := range stored {
		want[c.ID] = c.Terms[0].Text
	}
	assert.Equal(t, want, foldedTerms(t, s, "p-a"))
	assert.Equal(t, want, foldedTerms(t, s, "p-b"))

	names, err := cs.ListContextObjects(t.Context(), "p-c", workspace.RemoteLogDir)
	require.NoError(t, err)
	assert.Empty(t, names, "an unbound project holds no log")
}

// A workspace's terms and voice profiles are what its projects' logs fold
// to. A write in a workspace with no project, or limited to a project that
// holds no key, reaches no log: it is refused, and no row is written.
func TestContextWrites_ReachingNoLogAreRefused(t *testing.T) {
	s, token := newTestServer(t)
	cs := withPostgresTerms(t, s)
	vs, err := bvoice.NewPostgresVoiceStore(cs.DB())
	require.NoError(t, err)
	s.VoiceStore = vs

	rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/concepts", token,
		`{"domain":"harbour","terms":[{"text":"berth","locale":"en","status":"approved"}]}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	rec = serve(t, s, http.MethodPost, "/api/v1/test/voice-profiles", token, VoiceProfileRequest{Name: "House", Description: "plain"})
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	// A starter pack carries word rules, which are terms writes.
	rec = serve(t, s, http.MethodPost, "/api/v1/test/voice-profiles/from-starter", token, CreateFromStarterRequest{Pack: "professional-b2b"})
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	boundProject(t, cs, "p-unbound", "")
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/concepts", token,
		`{"project_id":"p-unbound","terms":[{"text":"quay","locale":"en","status":"approved"}]}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	tb, err := s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	stored, err := tb.Concepts(t.Context())
	require.NoError(t, err)
	assert.Empty(t, stored, "no row is written")
	profiles, err := vs.ListProfiles(t.Context(), "test-ws")
	require.NoError(t, err)
	assert.Empty(t, profiles)

	boundProject(t, cs, "p-bound", "prj_reachesnologaaaaaaaaaaaaaaaa")
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/concepts", token,
		`{"domain":"harbour","terms":[{"text":"berth","locale":"en","status":"approved"}]}`)
	assert.Equal(t, http.StatusCreated, rec.Code, "with a bound project the write lands: %s", rec.Body.String())
	rec = serve(t, s, http.MethodPost, "/api/v1/test/voice-profiles", token, VoiceProfileRequest{Name: "House", Description: "plain"})
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

// Approving a context scan in a workspace with no project creates the first
// project, so the profile and the candidate terms land in its log. Every
// other write that reaches no log stays refused
// (TestContextWrites_ReachingNoLogAreRefused).
func TestContextScanApproval_InAnEmptyWorkspaceCreatesTheFirstProject(t *testing.T) {
	s, token := newTestServer(t)
	cs := withPostgresTerms(t, s)
	vs, err := bvoice.NewPostgresVoiceStore(cs.DB())
	require.NoError(t, err)
	s.VoiceStore = vs
	wireContextScan(t, s)
	job := &jobs.ContextScanJob{
		ID: id.New(), WorkspaceID: "test-ws", WorkspaceSlug: "test",
		Status: jobs.ContextScanStatusCompleted, Request: json.RawMessage(`{"paste_text":"We write plainly."}`),
	}
	require.NoError(t, s.ContextScanStore.CreateContextScanJob(t.Context(), job))
	require.NoError(t, s.ContextScanStore.UpdateContextScanJobStatus(t.Context(), job.ID, jobs.ContextScanStatusCompleted, ""))

	rec := serve(t, s, http.MethodPost, "/api/v1/test/context-scans/"+job.ID+"/approve", token, map[string]any{
		"profile": map[string]any{"name": "House", "description": "plain"},
		"locale":  "en",
		"terms":   []map[string]any{{"term": "berth"}, {"term": "quay"}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got ContextScanApproveResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.NotNil(t, got.ProjectCreated, "the approval names the project it created")
	assert.Equal(t, "Test", got.ProjectCreated.Name, "named for the workspace")
	assert.NotEmpty(t, got.ProjectCreated.ContextKey, "with a log to record in")
	assert.Equal(t, 2, got.ConceptsCreated)

	projects, err := cs.ListWorkspaceProjects(t.Context(), "test-ws")
	require.NoError(t, err)
	require.Len(t, projects, 1)
	assert.ElementsMatch(t, []string{"berth", "quay"}, slices.Collect(maps.Values(foldedTerms(t, s, projects[0].ID))),
		"the candidates are in the new project's log")
	profiles, err := vs.ListProfiles(t.Context(), "test-ws")
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	assert.Equal(t, "House", profiles[0].Name)

	// A second approval finds the project and creates no other.
	rec = serve(t, s, http.MethodPost, "/api/v1/test/context-scans/"+job.ID+"/approve", token, map[string]any{
		"profile": map[string]any{"name": "House", "description": "plain"},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got = ContextScanApproveResponse{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Nil(t, got.ProjectCreated)
	projects, err = cs.ListWorkspaceProjects(t.Context(), "test-ws")
	require.NoError(t, err)
	assert.Len(t, projects, 1)
}
