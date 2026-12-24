package server

import (
	"encoding/json"
	"net/http"
	"testing"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	openText    = "synergy in the open project"
	closedText  = "synergy in the closed project"
	foreignText = "synergy in the other workspace"
)

// walkFixture is a workspace with two projects whose content uses
// "synergy", a member denied view on one of them, a project of another
// workspace with the same word, a concept for the word and a change-set that
// forbids it.
type walkFixture struct {
	s             *Server
	owner, member string
	changeSetID   string
	conceptID     string
}

func newWalkFixture(t *testing.T) walkFixture {
	t.Helper()
	s, owner := newTestServer(t)
	ctx := t.Context()
	ks, err := knowledge.NewPostgresKnowledgeStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	s.KnowledgeStore = ks

	addProject := func(id, wsID, text string) {
		require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
			ID: id, Name: id, DefaultSourceLanguage: "en",
			TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: wsID,
		}))
		b := &model.Block{ID: "b-" + id, Translatable: true, SourceLocale: "en"}
		b.SetSourceText(text)
		require.NoError(t, s.ContentStore.StoreItem(ctx, id, "main", &platstore.Item{Name: "en.json", Format: "json"}))
		require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, id, "main", "en.json", []*model.Block{b}))
	}
	addProject("p-open", "test-ws", openText)
	addProject("p-closed", "test-ws", closedText)
	addWorkspaceWithOwner(t, s, "ws-b", "wsb", "user-b", "b@example.com")
	addProject("p-foreign", "ws-b", foreignText)

	member := addWorkspaceMember(t, s, "member-walk", "member-walk@example.com", platauth.RoleMember)
	require.NoError(t, s.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: "test-ws", SubjectType: platauth.DenySubjectUser, SubjectID: "member-walk",
		ProjectID: "p-closed", DeniedPerms: platauth.PermViewContent,
	}, nil))

	synergy := termtypes.Concept{ID: "c-synergy", Terms: []termtypes.Term{
		{Text: "synergy", Locale: "en", Status: model.TermForbidden},
	}}
	tb, err := s.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(ctx, synergy))

	cs := &knowledge.ChangeSet{WorkspaceID: "test-ws", Name: "ban", CreatedBy: "test-user"}
	require.NoError(t, ks.CreateChangeSet(ctx, cs))
	ban := synergy
	ban.ID = "c-synergy-ban"
	payload, err := json.Marshal(knowledge.ConceptCreatePayload{Concept: ban})
	require.NoError(t, err)
	require.NoError(t, ks.AppendOp(ctx, &knowledge.ChangeSetOp{
		WorkspaceID: "test-ws", ChangesetID: cs.ID, Op: knowledge.OpConceptCreate,
		Payload: payload, CreatedBy: "test-user",
	}))
	return walkFixture{s: s, owner: owner, member: member, changeSetID: cs.ID, conceptID: synergy.ID}
}

func (f walkFixture) get(t *testing.T, token, path string) (int, string) {
	t.Helper()
	rec := memoryReq(t, f.s, http.MethodGet, "/api/v1/test"+path, token, "")
	return rec.Code, rec.Body.String()
}

// TestContentWalks_SkipProjectsTheCallerMayNotView: the change-set blast
// radius, the concept blast radius and the concept's projects by scan show
// content only from projects the caller may view, and never from another
// workspace.
func TestContentWalks_SkipProjectsTheCallerMayNotView(t *testing.T) {
	f := newWalkFixture(t)
	paths := []string{
		"/changesets/" + f.changeSetID + "/blast-radius?fresh=1",
		"/concepts/" + f.conceptID + "/blast-radius",
		"/context/concepts/" + f.conceptID + "/projects",
	}
	for _, path := range paths {
		code, body := f.get(t, f.member, path)
		require.Equal(t, http.StatusOK, code, path+": "+body)
		assert.Contains(t, body, "p-open", path)
		assert.NotContains(t, body, "p-closed", path)
		assert.NotContains(t, body, "closed project", path)
		assert.NotContains(t, body, "other workspace", path)

		code, body = f.get(t, f.owner, path)
		require.Equal(t, http.StatusOK, code, path+": "+body)
		assert.Contains(t, body, "p-open", path)
		assert.Contains(t, body, "p-closed", path)
		assert.NotContains(t, body, "other workspace", path)
	}
}

// TestTrialFindings_NeedViewOnTheProject: a trial on a stream needs view
// permission on its project, which has to be a project of the workspace.
func TestTrialFindings_NeedViewOnTheProject(t *testing.T) {
	f := newWalkFixture(t)
	trial := func(project string) string {
		return "/changesets/" + f.changeSetID + "/pilots/" + project + "/main/findings"
	}

	for _, refused := range []struct{ token, project string }{
		{f.member, "p-closed"},
		{f.member, "p-foreign"},
		{f.owner, "p-foreign"},
	} {
		code, body := f.get(t, refused.token, trial(refused.project))
		assert.Equal(t, http.StatusNotFound, code, refused.project+": "+body)
		assert.NotContains(t, body, "synergy in", refused.project)
	}

	code, body := f.get(t, f.member, trial("p-open"))
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, openText)
	code, body = f.get(t, f.owner, trial("p-closed"))
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, closedText)
}
