package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
	"github.com/neokapi/neokapi/host/facetest/fixture"
)

// The server leg of the face parity record for the governance questions.
//
// The local faces answer explain, the decision context and impact over a
// checkout: its recipe, its voice store and its terms, all projections of the
// project's operation log. The server holds the recipe's governance document a
// push carried and the log the checkout pushed, and answers through the same
// resolver over them. Given the same project, both venues give the same
// fingerprints: the decision context then and now, and every collection's
// fingerprint before and after a change.
func TestFaceParity_ServerGovernanceMatchesTheCheckout(t *testing.T) {
	p := facetest.Write(t)
	facetest.ApproveDecision(t, p)
	ctx := t.Context()

	a := &host.App{}
	a.ActAs(host.TestPerson)
	a.InitRegistries()
	t.Cleanup(a.Shutdown)
	cmd := host.NewEnvCommand(ctx, "parity")
	host.AddProjectFlag(cmd)
	host.AddResourceFlags(cmd)
	require.NoError(t, cmd.Flags().Set("project", p.Recipe))

	// The local answers.
	person, err := a.ContextNeighbours(ctx, cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindPerson}})
	require.NoError(t, err)
	localID, err := host.DecisionArg(fixture.DecisionRef(t, person))
	require.NoError(t, err)
	local, err := a.ContextDecisionContext(ctx, cmd, contextnav.DecisionContextRequest{Decision: localID})
	require.NoError(t, err)
	require.Equal(t, contextnav.CheckMatches, local.Check, "the record's local answer")

	changes := map[string]contextnav.Change{
		"kind=voice&profile=defaults&voice=pack:technical-docs":            {Kind: contextnav.ChangeVoice, Profile: contextnav.DefaultsVoice, Voice: "pack:technical-docs"},
		"kind=move&collection=App&to=" + url.QueryEscape(fixture.NavPoint): {Kind: contextnav.ChangeMove, Collection: "App", To: fixture.NavPoint},
		"kind=term_rule&term=berth&replacement=kai&locale=nb":              {Kind: contextnav.ChangeTermRule, Term: "berth", Replacement: "kai", Locale: "nb"},
	}
	// A person states a rule on the concept's term, which the log carries.
	_, err = a.RecordContextObservation(ctx, host.ContextObserveRequest{
		Actor:   optypes.Actor{Kind: optypes.ActorPerson, Name: "Ana"},
		Project: p.Recipe, Term: "content memory", InsteadOf: []string{"translation memory"},
	})
	require.NoError(t, err)
	localConcept, err := a.ContextNeighbours(ctx, cmd, contextnav.NeighboursRequest{
		Node: contextnav.Ref{Kind: contextnav.KindConcept, ID: fixture.NavConcept}, Relation: "decided_by",
	})
	require.NoError(t, err)
	localImpact := map[string]*contextnav.ImpactAnswer{}
	for q, change := range changes {
		localImpact[q], err = a.ContextImpact(ctx, cmd, change)
		require.NoError(t, err, q)
	}

	// The project on the server: its governance document, its operation log
	// and the decision, as a push lands them.
	srv, token := newTestServer(t)
	hs := httptest.NewServer(srv.GetEcho())
	t.Cleanup(hs.Close)
	proj := &platstore.Project{
		Name: "Fjordline", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, proj))

	recipe, err := project.Load(p.Recipe)
	require.NoError(t, err)
	doc, digest, err := project.EncodeGovernance(recipe)
	require.NoError(t, err)
	applier, ok := srv.ContentStore.(platstore.PushApplyStore)
	require.True(t, ok)
	require.NoError(t, applier.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(ctx, &platstore.ProjectGovernance{
			ProjectID: proj.ID, Stream: "main", Digest: digest, Document: doc,
		})
	}))

	pkg, _, err := a.ProjectContextPackage(ctx, p.Recipe)
	require.NoError(t, err)
	remote := contextRemote(t, hs.URL, "test", proj.ID, token)
	var objects []workspace.Object
	for _, d := range pkg.Layout {
		objects = append(objects, workspace.Object{Name: d.Path, Data: d.Data})
	}
	require.NoError(t, remote.Put(ctx, objects...))
	// The checkout's governed terms wait until another member approves them.
	approveWaiting(t, srv, proj.ID)

	d := local.Decision
	document := d.Path
	if document == "" {
		document = d.Document
	}
	ds, ok := srv.ContentStore.(platstore.DecisionStore)
	require.True(t, ok)
	_, err = ds.UpsertUnitDecisions(ctx, proj.ID, "main", []venue.UnitDecision{{
		ItemName: document, Unit: d.Unit, Variant: d.Variant, Status: d.Status,
		ReviewState: d.ReviewState, DecidedBy: d.Actor, DecidedAt: d.At.UTC().Format(time.RFC3339Nano),
		GoverningFingerprint: d.GoverningFingerprint,
	}})
	require.NoError(t, err)

	get := func(path string, out any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/test/"+proj.ID+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", path, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out))
	}

	// The decision context: the same reconstruction, checked against the
	// fingerprint the checkout recorded.
	var server contextnav.DecisionContextAnswer
	get("/context/decision?decision="+url.QueryEscape(contextnav.DecisionRefID(document, d.Unit, d.Variant)), &server)
	assert.Equal(t, contextnav.CheckMatches, server.Check, "the server's reconstruction is the fingerprint the decision recorded")
	require.NotNil(t, server.Then)
	require.NotNil(t, server.Now)
	assert.Equal(t, local.Then.Fingerprint, server.Then.Fingerprint, "then")
	assert.Equal(t, local.Now.Fingerprint, server.Now.Fingerprint, "now")
	assert.Equal(t, fixture.DecisionFactsFrom(local), fixture.DecisionFactsFrom(&server), "the record's decision facts")

	// Who decided on the concept's term rules. The checkout recorded the
	// observation in the project's operation log, and the push carried it, so
	// the server lists it as the checkout does.
	var serverConcept contextnav.NeighboursAnswer
	get("/context/neighbours?relation=decided_by&node="+url.QueryEscape("concept:"+fixture.NavConcept), &serverConcept)
	require.Len(t, serverConcept.Shelves, 1)
	require.Len(t, localConcept.Shelves, 1)
	require.NotEmpty(t, localConcept.Shelves[0].Items, "the checkout lists the rule stated on its term: %+v", localConcept.Shelves[0])
	assert.NotContains(t, serverConcept.Shelves[0].Note, "does not read", "the server reads its context operations")
	deciders := conceptDeciders(localConcept.Shelves[0])
	assert.Equal(t, deciders, conceptDeciders(serverConcept.Shelves[0]), "who decided on the term")

	// The same observation, recorded on the server through its ledger
	// writer, lists beside the pushed one in the same form.
	cos, ok := platstore.ContextObjects(srv.ContentStore)
	require.True(t, ok)
	key, err := cos.ContextKey(ctx, proj.ID)
	require.NoError(t, err)
	ledger, err := srv.ContextLedger(ctx, proj.ID, LedgerMember{UserID: "test-user", Permissions: platauth.PermViewContent | platauth.PermTranslate})
	require.NoError(t, err)
	rule := profile.TermRule{Term: "translation memory", Replacement: "content memory"}
	_, err = ledger.Append(ctx, contextop.Record{
		Project: workspace.ProjectKey(key), Kind: contextop.KindObserve,
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &rule},
	})
	require.NoError(t, err)
	serverConcept = contextnav.NeighboursAnswer{}
	get("/context/neighbours?relation=decided_by&node="+url.QueryEscape("concept:"+fixture.NavConcept), &serverConcept)
	require.Len(t, serverConcept.Shelves, 1)
	assert.Equal(t, append(slices.Clone(deciders), deciders...), conceptDeciders(serverConcept.Shelves[0]),
		"the server's own record lists as the checkout's does")

	// Impact: every kind of change is evaluated, to the same fingerprints.
	for q := range changes {
		var ans contextnav.ImpactAnswer
		get("/context/impact?"+q, &ans)
		assert.True(t, ans.Evaluated, q)
		assert.Equal(t, impactFingerprints(localImpact[q]), impactFingerprints(&ans), q)
	}
}

// impactFingerprints is each collection's fingerprints before and after, per
// language.
func impactFingerprints(a *contextnav.ImpactAnswer) map[string]map[string]contextnav.FingerprintPair {
	out := map[string]map[string]contextnav.FingerprintPair{}
	for _, s := range a.Scopes {
		out[s.Collection] = map[string]contextnav.FingerprintPair{}
		for _, l := range s.Locales {
			out[s.Collection][l.Locale] = l.Fingerprint
		}
	}
	return out
}

// conceptDeciders is a decided_by shelf as both venues can state it: each
// operation's kind, status and subject, in order. The actor's name is left
// out: a checkout names the person at the keyboard, and the server names the
// member who pushed the segment.
func conceptDeciders(s contextnav.Shelf) []string {
	out := []string{}
	for _, it := range s.Items {
		out = append(out, it.Kind+"|"+it.Status+"|"+it.Text)
	}
	return out
}
