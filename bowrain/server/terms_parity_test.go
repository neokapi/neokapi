package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/devenvtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
	"github.com/neokapi/neokapi/host/facetest/fixture"
)

// One edit, made once in the web and once in kapi, is one history.
//
// Two copies of the same project start from the same operation log. In one,
// a person adds a Norwegian term to a concept in kapi and approves a
// translation there. In the other, the project lives on the server: the
// same person makes the same edit through the concept route and approves the
// same translation in the web. Both logs fold to the same concepts, both
// approvals record one governing fingerprint, and the server's decision
// context reconstructs the web approval as made under the context it names.
func TestTermsParity_AWebEditIsTheSameHistoryAsAKapiEdit(t *testing.T) {
	ctx := t.Context()
	edited := func(c termtypes.Concept) termtypes.Concept {
		c.Terms = append(c.Terms, termtypes.Term{Text: "kai", Locale: "nb", Status: model.TermApproved})
		return c
	}
	var berth termtypes.Concept
	for _, c := range fixture.Concepts() {
		if c.ID == "c-berth" {
			berth = c
		}
	}
	require.NotEmpty(t, berth.ID)

	// kapi: the edit through the checkout's projector, then the approval. The
	// App stays on this machine's workspace when the second copy below moves
	// the test to another.
	p := facetest.Write(t)
	a := &host.App{}
	a.ActAs(host.TestPerson)
	a.InitRegistries()
	a.SetWorkspaceRoot(host.DefaultWorkspaceDir())
	t.Cleanup(a.Shutdown)
	w, err := a.Projector(ctx, p.Root)
	require.NoError(t, err)
	require.NoError(t, w.Terms().AddConcept(ctx, edited(berth)))
	facetest.ApproveDecision(t, p)

	cmd := host.NewEnvCommand(ctx, "parity")
	host.AddProjectFlag(cmd)
	host.AddResourceFlags(cmd)
	require.NoError(t, cmd.Flags().Set("project", p.Recipe))
	person, err := a.ContextNeighbours(ctx, cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindPerson}})
	require.NoError(t, err)
	localID, err := host.DecisionArg(fixture.DecisionRef(t, person))
	require.NoError(t, err)
	local, err := a.ContextDecisionContext(ctx, cmd, contextnav.DecisionContextRequest{Decision: localID})
	require.NoError(t, err)
	require.Equal(t, contextnav.CheckMatches, local.Check)
	require.NotEmpty(t, local.Decision.GoverningFingerprint)
	document := local.Decision.Path
	if document == "" {
		document = local.Decision.Document
	}

	// The server: a second copy of the project, pushed before the edit. It is
	// a checkout on another machine, so its workspace holds none of the edit.
	devenvtest.AnotherDataRoot(t)
	before := facetest.Write(t)
	b := &host.App{}
	b.ActAs(host.TestPerson)
	b.InitRegistries()
	t.Cleanup(b.Shutdown)
	srv, token := newTestServer(t)
	cs := withPostgresTerms(t, srv)
	hs := httptest.NewServer(srv.GetEcho())
	t.Cleanup(hs.Close)
	proj := &platstore.Project{
		Name: "Fjordline", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, cs.CreateProject(ctx, proj))
	recipe, err := project.Load(before.Recipe)
	require.NoError(t, err)
	doc, digest, err := project.EncodeGovernance(recipe)
	require.NoError(t, err)
	require.NoError(t, cs.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(ctx, &platstore.ProjectGovernance{
			ProjectID: proj.ID, Stream: "main", Digest: digest, Document: doc,
		})
	}))
	pkg, _, err := b.ProjectContextPackage(ctx, before.Recipe)
	require.NoError(t, err)
	var objects []workspace.Object
	for _, d := range pkg.Layout {
		objects = append(objects, workspace.Object{Name: d.Path, Data: d.Data})
	}
	require.NoError(t, contextRemote(t, hs.URL, "test", proj.ID, token).Put(ctx, objects...))
	// The checkout's governed terms wait until another member approves them.
	approveWaiting(t, srv, proj.ID)

	// The push brought the checkout's concepts into the workspace's terms, at
	// the same ids: the rows are what the pushed log folds to.
	tb, err := srv.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	for _, c := range fixture.Concepts() {
		_, held, err := tb.GetConcept(ctx, c.ID)
		require.NoError(t, err)
		require.True(t, held, "concept %s from the pushed log", c.ID)
	}

	// The web: the same edit through the concept route.
	rec := memoryReq(t, srv, http.MethodGet, "/api/v1/test/concepts/c-berth", token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var info venue.ConceptInfo
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &info))
	rec = memoryReq(t, srv, http.MethodPatch, "/api/v1/test/concepts/c-berth", token, conceptSave(t, conceptOf(info), func(c *termtypes.Concept) {
		c.Definition = berth.Definition
		c.Terms = []termtypes.Term{
			{Text: "berth", Locale: "en", Status: model.TermPreferred}, {Text: "kai", Locale: "nb", Status: model.TermApproved},
		}
	}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The same concepts, folded from either log.
	serverLog, key, err := srv.ProjectLog(ctx, proj.ID)
	require.NoError(t, err)
	fromServer, err := projector.ConceptsAsOf(ctx, serverLog, key, time.Time{})
	require.NoError(t, err)
	// The kapi log, read as the server reads a pushed log: the checkout's
	// package on a project of its own, bound after the web edit.
	kapiCopy := &platstore.Project{
		Name: "Fjordline kapi", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, cs.CreateProject(ctx, kapiCopy))
	kapiPkg, _, err := a.ProjectContextPackage(ctx, p.Recipe)
	require.NoError(t, err)
	var kapiObjects []workspace.Object
	for _, d := range kapiPkg.Layout {
		kapiObjects = append(kapiObjects, workspace.Object{Name: d.Path, Data: d.Data})
	}
	require.NoError(t, contextRemote(t, hs.URL, "test", kapiCopy.ID, token).Put(ctx, kapiObjects...))
	approveWaiting(t, srv, kapiCopy.ID)
	kapiLog, kapiKey, err := srv.ProjectLog(ctx, kapiCopy.ID)
	require.NoError(t, err)
	require.Equal(t, w.Key(), kapiKey)
	fromKapi, err := projector.ConceptsAsOf(ctx, kapiLog, kapiKey, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, termsByConcept(fromKapi), termsByConcept(fromServer))

	// The web approval of the same translation.
	blk := &model.Block{ID: fixture.DecisionKey, Translatable: true}
	blk.SetSourceText("Berth")
	blk.SetTargetText("nb", "Kai")
	require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: document, Format: "json"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", document, []*model.Block{blk}))
	rows, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "main", ItemName: document, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	sb, err := cs.GetBlock(ctx, proj.ID, "main", rows[0].ID)
	require.NoError(t, err)
	body, err := json.Marshal(change.Set{Ops: []change.Op{
		decide(at(document, rows[0].ID, "nb"), platstore.TargetRevision(sb, "nb"), change.OutcomeEstablish)}})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, do(t, srv, http.MethodPost,
		"/api/v1/test/projects/"+proj.ID+"/streams/main/changes", token, string(body)))

	decisions, err := cs.ListUnitDecisions(ctx, proj.ID, "main")
	require.NoError(t, err)
	require.Len(t, decisions, 1)
	web := decisions[0]
	assert.Equal(t, local.Decision.GoverningFingerprint, web.GoverningFingerprint,
		"the web approval records the fingerprint the kapi approval recorded")

	rec = memoryReq(t, srv, http.MethodGet, "/api/v1/test/"+proj.ID+"/context/decision?decision="+
		url.QueryEscape(contextnav.DecisionRefID(web.ItemName, web.Unit, web.Variant)), token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var answer contextnav.DecisionContextAnswer
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	require.NotNil(t, answer.Then)
	assert.Equal(t, contextnav.CheckMatches, answer.Check, "%v then=%s now=%s recorded=%s at=%s",
		answer.Notes, answer.Then.Fingerprint, answer.Now.Fingerprint, web.GoverningFingerprint, web.DecidedAt)
}

// termsByConcept is each concept's terms, by concept id, without the times a
// store stamps.
func termsByConcept(cs []termtypes.Concept) map[string][]termtypes.Term {
	out := map[string][]termtypes.Term{}
	for _, c := range cs {
		out[c.ID] = c.Terms
	}
	return out
}
