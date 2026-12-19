package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// gateCheckout is a checkout of a project as kapi opens it.
type gateCheckout struct {
	ws  *workspace.Workspace
	w   *projector.Projector
	key workspace.ProjectKey
}

func openGateCheckout(t *testing.T, key workspace.ProjectKey) gateCheckout {
	t.Helper()
	ctx := t.Context()
	ws, err := workspace.OpenLocal(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, project.StateDirName), 0o755))
	contextDB, err := ws.Context(ctx, key)
	require.NoError(t, err)
	db, err := projectdb.Open(ctx, project.LayoutAt(root), projectdb.WithWorkspace(projectdb.Stores{Context: contextDB, Graph: ws.Registry()}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	w, err := projector.ForProject(ws, key, db)
	require.NoError(t, err)
	return gateCheckout{ws: ws, w: w, key: key}
}

// push pushes the checkout's log to the project as the member token names.
func (co gateCheckout) push(t *testing.T, server, pid, token string) {
	t.Helper()
	require.NoError(t, co.tryPush(t, server, pid, token))
}

// tryPush is push, answering with the push's error.
func (co gateCheckout) tryPush(t *testing.T, server, pid, token string) error {
	t.Helper()
	sync := co.ws.NewSync(contextRemote(t, server, "test", pid, token), co.key, co.w.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds})
	_, err := sync.Push(t.Context())
	return err
}

// checkoutOf opens another person's checkout of the project, in a workspace
// of their own, and pulls the project into it as the member token names.
// Each person pushes from their own workspace, under its own writer id.
func (co gateCheckout) checkoutOf(t *testing.T, server, pid, token string) gateCheckout {
	t.Helper()
	other := openGateCheckout(t, co.key)
	_, err := other.ws.NewSync(contextRemote(t, server, "test", pid, token), other.key, other.w.Syncer(),
		workspace.SyncOptions{LocalKinds: projector.LocalKinds}).Pull(t.Context())
	require.NoError(t, err)
	return other
}

// gateMember adds a member with a workspace role and returns their token.
func gateMember(t *testing.T, s *Server, userID string, role platauth.Role) string {
	t.Helper()
	ctx := t.Context()
	user := &platauth.User{ID: userID, Email: userID + "@example.com", Name: userID}
	require.NoError(t, s.AuthStore.CreateUser(ctx, user))
	require.NoError(t, s.AuthStore.AddMember(ctx, "test-ws", userID, role))
	token, err := platauth.GenerateToken(user, s.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	return token
}

// termStatus reads one concept's first term's status as the workspace's terms
// hold it.
func termStatus(t *testing.T, s *Server, id string) model.TermStatus {
	t.Helper()
	tb, err := s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	c, held, err := tb.GetConcept(t.Context(), id)
	require.NoError(t, err)
	require.True(t, held, "concept %s", id)
	return c.Terms[0].Status
}

// gateProject is a project of the test workspace, with the workspace's terms
// recorded in its log.
func gateProject(t *testing.T, s *Server) *platstore.Project {
	t.Helper()
	withPostgresTerms(t, s)
	p := &platstore.Project{
		Name: "gate", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), p))
	return p
}

// foldedStatus folds the server's log, as every reader of it does, and
// returns one concept's first term's status.
func foldedStatus(t *testing.T, s *Server, pid, id string) model.TermStatus {
	t.Helper()
	log, key, err := s.ProjectLog(t.Context(), pid)
	require.NoError(t, err)
	concepts, err := projector.ConceptsAsOf(t.Context(), log, key, time.Time{})
	require.NoError(t, err)
	for _, c := range concepts {
		if c.ID == id {
			return c.Terms[0].Status
		}
	}
	require.FailNow(t, "the fold holds no concept "+id)
	return ""
}

// Nothing bypasses review because it arrived by push. A member who can only
// view the project pushes nothing. A translator's pushed edit banning a term
// stands as a suggestion: neither the workspace's terms nor any fold of the
// server's log applies it, and the project lists it for review. A manager
// keeps it, and it takes effect; the translator's own keep of it is
// refused. A manager's own pushed edit of a governed term waits for another
// member's review too, and takes effect once approved.
func TestTermsGate_APushedEditIsReviewedByItsPushersRole(t *testing.T) {
	s, owner := newTestServer(t)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	viewer := gateMember(t, s, "vi", platauth.RoleViewer)
	translator := gateMember(t, s, "tr", platauth.RoleMember)

	co := openGateCheckout(t, "prj_termsgatetermsgatetermsgate")
	berth := termtypes.Concept{ID: "c-berth", Terms: []termtypes.Term{{Text: "berth", Locale: "en", Status: model.TermApproved}}}
	require.NoError(t, co.w.Terms().AddConcept(ctx, berth))
	co.push(t, hs.URL, p.ID, owner)
	assert.Equal(t, model.TermApproved, termStatus(t, s, "c-berth"), "the owner's push took effect")

	// The translator bans the term in their checkout. A viewer may not push
	// it at all; the translator pushes it.
	trco := co.checkoutOf(t, hs.URL, p.ID, translator)
	banned := berth
	banned.Terms = []termtypes.Term{{Text: "berth", Locale: "en", Status: model.TermForbidden}}
	require.NoError(t, trco.w.Terms().AddConcept(ctx, banned))
	require.Error(t, trco.tryPush(t, hs.URL, p.ID, viewer), "a viewer pushes nothing")
	trco.push(t, hs.URL, p.ID, translator)
	assert.Equal(t, model.TermApproved, termStatus(t, s, "c-berth"), "the translator's pushed edit does not take effect")
	assert.Equal(t, model.TermApproved, foldedStatus(t, s, p.ID, "c-berth"), "nor does any fold of the server's log apply it")

	rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/"+p.ID+"/terms/suggestions", owner, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list TermsSuggestionsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Suggestions, 1)
	sg := list.Suggestions[0]
	assert.Equal(t, "tr", sg.By)
	require.Len(t, sg.Change.PutConcepts, 1)
	assert.Equal(t, model.TermForbidden, sg.Change.PutConcepts[0].Terms[0].Status)

	// The translator may not decide it: their keep of their own suggestion is
	// refused, as the deck refuses it, and changes nothing. A manager keeps it.
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/terms/suggestions/"+sg.ID+"/keep", translator, "")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), keepRefusedOwnWork)
	assert.Equal(t, model.TermApproved, termStatus(t, s, "c-berth"), "the translator's keep changes nothing")
	assert.Equal(t, model.TermApproved, foldedStatus(t, s, p.ID, "c-berth"))
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/terms/suggestions/"+sg.ID+"/keep", owner, "")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, model.TermForbidden, termStatus(t, s, "c-berth"), "the kept suggestion took effect")
	assert.Equal(t, model.TermForbidden, foldedStatus(t, s, p.ID, "c-berth"))

	// The manager's own pushed edit takes effect at once.
	preferred := berth
	preferred.Terms = []termtypes.Term{{Text: "berth", Locale: "en", Status: model.TermPreferred}}
	require.NoError(t, co.w.Terms().AddConcept(ctx, preferred))
	co.push(t, hs.URL, p.ID, owner)
	assert.Equal(t, model.TermForbidden, termStatus(t, s, "c-berth"), "the manager's own governed edit waits")
	assert.Equal(t, model.TermForbidden, foldedStatus(t, s, p.ID, "c-berth"))

	rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/"+p.ID+"/terms/suggestions", owner, "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Suggestions, 1)
	assert.Equal(t, "test-user", list.Suggestions[0].By)

	approveWaiting(t, s, p.ID)
	assert.Equal(t, model.TermPreferred, termStatus(t, s, "c-berth"), "the approved edit took effect")
	assert.Equal(t, model.TermPreferred, foldedStatus(t, s, p.ID, "c-berth"))
	rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/"+p.ID+"/terms/suggestions", owner, "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.Empty(t, list.Suggestions)
}

// A translator's voice profile edit is accepted at the push and demoted by
// the verdict recorded with it, so the checkout that made it reads the
// manager's profile once it pulls. One that reaches the log another way is
// applied by no fold of it: the voice profiles the server resolves
// governance from are the manager's.
func TestTermsGate_AVoiceEditIsGatedInEveryFold(t *testing.T) {
	s, owner := newTestServer(t)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	translator := gateMember(t, s, "tr", platauth.RoleMember)

	owners := openGateCheckout(t, "prj_termsgatevoicevoicevoicevoi")
	require.NoError(t, owners.w.Voice().CreateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Plain."}))
	owners.push(t, hs.URL, p.ID, owner)
	co := owners.checkoutOf(t, hs.URL, p.ID, translator)
	require.NoError(t, co.w.Voice().UpdateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Loud."}))
	co.push(t, hs.URL, p.ID, translator)
	_, err := co.ws.NewSync(contextRemote(t, hs.URL, "test", p.ID, translator), co.key, co.w.Syncer(),
		workspace.SyncOptions{LocalKinds: projector.LocalKinds}).Pull(ctx)
	require.NoError(t, err)
	held, err := co.w.Voice().GetProfile(ctx, "house")
	require.NoError(t, err)
	assert.Equal(t, "Plain.", held.Description, "the checkout that made the edit reads it as a suggestion")

	// The same write, in the log under the translator's name.
	ops, err := co.ws.Select(ctx, workspace.OpQuery{Project: co.key, KindPrefix: projector.KindVoice})
	require.NoError(t, err)
	workspace.SortOps(ops)
	data, err := workspace.EncodeSegment(ops[len(ops)-1:])
	require.NoError(t, err)
	require.NoError(t, s.ContentStore.(platstore.ContextObjectStore).PutContextObjects(ctx, p.ID, platstore.Pusher{UserID: "tr"},
		[]platstore.ContextObject{{Name: workspace.SegmentName("trwriter", ops[len(ops)-1].ID), Data: data}}))

	log, key, err := s.ProjectLog(ctx, p.ID)
	require.NoError(t, err)
	voices, err := projector.VoiceProfilesAsOf(ctx, log, key, time.Time{})
	require.NoError(t, err)
	require.Contains(t, voices, "house")
	assert.Equal(t, "Plain.", voices["house"].Description, "the translator's edit is applied by no fold")
}

// An operation the log holds cannot be pushed again with other bytes: a
// forged copy of the manager's terms write under its id is refused.
func TestTermsGate_AForgedCopyOfAHeldTermsWriteIsRefused(t *testing.T) {
	s, owner := newTestServer(t)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	translator := gateMember(t, s, "tr", platauth.RoleMember)

	co := openGateCheckout(t, "prj_termsgateforgedforgedforgedf")
	require.NoError(t, co.w.Terms().AddConcept(ctx, termtypes.Concept{ID: "c-berth", Terms: []termtypes.Term{{Text: "berth", Locale: "en", Status: model.TermApproved}}}))
	co.push(t, hs.URL, p.ID, owner)
	ops, err := co.ws.Select(ctx, workspace.OpQuery{Project: co.key, KindPrefix: projector.KindTerms})
	require.NoError(t, err)
	require.NotEmpty(t, ops)

	forged, err := projector.TermsWrite(co.key, ops[0].At, projector.Origin{}, projector.TermsChange{PutConcepts: []termtypes.Concept{
		{ID: "c-berth", Terms: []termtypes.Term{{Text: "berth", Locale: "en", Status: model.TermForbidden}}},
	}})
	require.NoError(t, err)
	forged.ID = ops[0].ID
	data, err := workspace.EncodeSegment([]workspace.Op{forged})
	require.NoError(t, err)
	err = contextRemote(t, hs.URL, "test", p.ID, translator).Put(ctx, workspace.Object{Name: workspace.SegmentName("forger", forged.ID), Data: data})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "other content")
	assert.Equal(t, model.TermApproved, termStatus(t, s, "c-berth"))
}
