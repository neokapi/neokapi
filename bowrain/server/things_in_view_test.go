package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// thingsEnv is a workspace whose role "member" holds every permission, with
// one of each thing that has an id of its own in the project feeds.
type thingsEnv struct {
	*connectorEnv
	task, job, delivery, entry, concept, comment, observation  string
	rule, run, flow, activity, collection, asset, item, change string
	proposal, convergence, changeset                           string
}

func newThingsEnv(t *testing.T) *thingsEnv {
	t.Helper()
	env := &thingsEnv{connectorEnv: newConnectorEnv(t)}
	srv, ctx, feeds := env.srv, t.Context(), env.feeds
	require.NoError(t, srv.AuthStore.SetWorkspaceRoleOverride(ctx, env.wsID, platauth.RoleMember, platauth.PermAll))
	cs := srv.ContentStore.(*bstore.PostgresStore)
	db := cs.SQLDB()

	srv.TaskStore = bstore.NewTaskStore(db)
	task := &bstore.Task{WorkspaceID: env.wsID, ProjectID: feeds, Type: "review", Title: "Review the feed"}
	require.NoError(t, srv.TaskStore.Create(ctx, task))
	env.task = task.ID

	env.job = "job-feeds"
	require.NoError(t, srv.JobStore.CreateJob(ctx, &jobs.TranslationJob{
		ID: env.job, WorkspaceSlug: env.ws, ProjectID: feeds, ItemName: "en.json", TargetLocale: "fr", Status: jobs.StatusQueued,
	}))

	srv.ConnectorDeliveries = bstore.NewConnectorDeliveryStore(db)
	env.delivery = "delivery-feeds"
	require.NoError(t, srv.ConnectorDeliveries.Start(ctx, bstore.ConnectorDelivery{
		ID: env.delivery, WorkspaceID: env.wsID, ConnectorID: "bound", Files: 1,
	}))

	tm, err := srv.wsStores.getMemory(ctx, env.ws)
	require.NoError(t, err)
	env.entry = "entry-feeds"
	require.NoError(t, tm.Add(ctx, memory.Entry{
		ID: env.entry, ProjectID: feeds, HintSrcLang: "en", CreatedAt: time.Now(), UpdatedAt: time.Now(),
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Unpublished"}}}, "fr": {{Text: &model.TextRun{Text: "Inédit"}}},
		},
	}))

	ks, err := knowledge.NewPostgresKnowledgeStore(cs.DB())
	require.NoError(t, err)
	srv.KnowledgeStore = ks
	tb, err := srv.wsStores.getTerms(ctx, env.ws)
	require.NoError(t, err)
	env.concept = "c-feeds"
	for id, project := range map[string]string{env.concept: feeds, "c-open": env.pid} {
		c := termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: "term " + id, Locale: "en", Status: model.TermPreferred}}}
		termscope.Limit(&c, project)
		require.NoError(t, tb.AddConcept(ctx, c))
	}
	comment := &knowledge.Comment{WorkspaceID: env.wsID, ConceptID: env.concept, Body: "Ask the feed team", Author: "someone"}
	require.NoError(t, ks.AddComment(ctx, comment))
	observation := &knowledge.Observation{WorkspaceID: env.wsID, ConceptID: env.concept, Kind: knowledge.ObservationCompetitor, Quote: "Feedly"}
	require.NoError(t, ks.AddObservation(ctx, observation))
	env.comment, env.observation = comment.ID, observation.ID
	env.changeset = env.propose(t, "Rename the feed term", "someone", env.addsTerm(t, env.concept, "newsfeed"))

	srv.AutomationRuleStore = event.NewRuleStore(db)
	env.rule = "rule-feeds"
	require.NoError(t, srv.AutomationRuleStore.CreateRule(ctx, &event.StoredRule{
		ID: env.rule, ProjectID: feeds, Name: "Notify", Trigger: platev.EventPushCompleted,
		Actions: []event.AutomationAction{{Type: "notify"}}, Enabled: true,
	}))
	srv.AutomationRunStore = bstore.NewAutomationRunStore(db)
	env.run = "run-feeds"
	require.NoError(t, srv.AutomationRunStore.CreateRun(ctx, &bstore.AutomationRun{
		ID: env.run, ProjectID: feeds, TriggerType: string(platev.EventPushCompleted), Status: bstore.RunStatusRunning,
	}))
	srv.FlowDefStore = bstore.NewFlowDefStore(db)
	env.flow = "flow-feeds"
	require.NoError(t, srv.FlowDefStore.Create(ctx, feeds, &flow.FlowDefinition{ID: env.flow, Name: "Feed flow", Source: "project"}))

	srv.ActivityStore = bstore.NewActivityStore(db)
	srv.AuditLogger = event.NewAuditLogger(db, srv.EventBus)
	activity := &bstore.Activity{WorkspaceID: env.wsID, ProjectID: feeds, Type: "push", Summary: "Pushed", Kind: bstore.FeedKindReviewSummary}
	require.NoError(t, srv.ActivityStore.Create(ctx, activity))
	env.activity = activity.ID

	collection := &platstore.Collection{ProjectID: feeds, Name: "Feed files", Kind: "files"}
	require.NoError(t, cs.CreateCollection(ctx, collection))
	asset := &venue.Asset{ItemName: "en.json", SourceID: "img", BlobKey: strings.Repeat("a", 64), Filename: "feed.png"}
	require.NoError(t, cs.StoreAsset(ctx, feeds, "main", asset))
	env.collection, env.asset = collection.ID, asset.ID

	srv.ReviewQueueStore = bstore.NewReviewQueueStore(db)
	item := &bstore.ReviewItem{ProjectID: feeds, Type: "entity", Data: []byte(`{}`), Locale: "fr"}
	require.NoError(t, srv.ReviewQueueStore.CreateItem(ctx, item))
	srv.SourceProposalStore = bstore.NewSourceProposalStore(db)
	proposal := &bstore.ProposedSourceChange{WorkspaceID: env.wsID, ProjectID: feeds, BlockID: "b1", ItemName: "en.json", ProposedSource: "New"}
	require.NoError(t, srv.SourceProposalStore.Create(ctx, proposal))
	srv.RecipeChangeStore = cs
	change := &bstore.PendingRecipeChange{WorkspaceID: env.wsID, ProjectID: feeds, Path: "defaults.voice", Value: []byte(`"acme"`)}
	require.NoError(t, cs.ProposeRecipeChange(ctx, change))
	srv.ConvergenceRunStore = bstore.NewConvergenceRunStore(db)
	run := &bstore.ConvergenceRun{ID: "converge-feeds", ProjectID: feeds, Stream: "main", Trigger: "cli", State: "running"}
	require.NoError(t, srv.ConvergenceRunStore.CreateRun(ctx, run))
	env.item, env.proposal, env.change, env.convergence = item.ID, proposal.ID, change.ID, run.ID
	return env
}

// addsTerm is the operation that adds a preferred term to a concept.
func (e *thingsEnv) addsTerm(t *testing.T, concept, text string) knowledge.ChangeSetOp {
	t.Helper()
	body, err := json.Marshal(knowledge.TermAddPayload{ConceptID: concept, Term: termtypes.Term{Text: text, Locale: "en", Status: model.TermPreferred}})
	require.NoError(t, err)
	return knowledge.ChangeSetOp{Op: knowledge.OpTermAdd, Payload: body}
}

// propose opens a draft change-set that holds ops and returns its id.
func (e *thingsEnv) propose(t *testing.T, name, author string, ops ...knowledge.ChangeSetOp) string {
	t.Helper()
	cs := &knowledge.ChangeSet{WorkspaceID: e.wsID, Name: name, CreatedBy: author}
	require.NoError(t, e.srv.KnowledgeStore.CreateChangeSet(t.Context(), cs))
	for _, op := range ops {
		op.WorkspaceID, op.ChangesetID, op.CreatedBy = e.wsID, cs.ID, author
		require.NoError(t, e.srv.KnowledgeStore.AppendOp(t.Context(), &op))
	}
	return cs.ID
}

func (e *thingsEnv) ask(t *testing.T, who, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "/api/v1/"+e.ws+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.jwts[who])
	rec := httptest.NewRecorder()
	e.srv.GetEcho().ServeHTTP(rec, req)
	return rec
}

type thingRequest struct{ id, method, path, body string }

// ofWorkspace are the routes that name a thing by its own id and no project.
func (e *thingsEnv) ofWorkspace() []thingRequest {
	named := `{"project_id":"` + e.pid + `"}`
	text := `{"source":"Hello","target":"Bonjour","source_locale":"en","target_locale":"fr","base_revision":"1"}`
	concept := `{"base_revision":"1","terms":[{"text":"feed","locale":"en"}]}`
	op := `{"op":"term.add","payload":{"concept_id":"c-open","term":{"text":"feed","locale":"en","status":"approved"}}}`
	return []thingRequest{
		{e.task, "GET", "/tasks/%s", ""},
		{e.task, "PATCH", "/tasks/%s", `{"title":"Mine now"}`},
		{e.task, "POST", "/tasks/%s/assign", `{"assignee_id":"someone"}`},
		{e.task, "POST", "/tasks/%s/complete", ""},
		{e.task, "POST", "/tasks/%s/cancel", ""},
		{e.task, "DELETE", "/tasks/%s", ""},
		{e.job, "GET", "/jobs/%s", ""},
		{e.job, "DELETE", "/jobs/%s", ""},
		{"bound", "GET", "/connectors/%s/status", ""},
		{"bound", "GET", "/connectors/%s/status?probe=1", ""},
		{"bound", "GET", "/connectors/%s/content", ""},
		{"bound", "PUT", "/connectors/%s", `{"type":"counting","config":{}}`},
		{"bound", "PUT", "/connectors/%s/pull-request-comment", `{"mode":"never"}`},
		{"bound", "POST", "/connectors/%s/fetch", named},
		{"bound", "POST", "/connectors/%s/publish", named},
		{"bound", "POST", "/connectors/%s/deliveries", `{"files":[]}`},
		{"bound", "GET", "/connectors/%s/deliveries/" + e.delivery, ""},
		{"bound", "DELETE", "/connectors/%s", ""},
		{e.entry, "PUT", "/translation-memory/%s", text},
		{e.entry, "DELETE", "/translation-memory/%s?base_revision=1", ""},
		{e.concept, "GET", "/concepts/%s", ""},
		{e.concept, "GET", "/concepts/%s/story", ""},
		{e.concept, "GET", "/concepts/%s/relations", ""},
		{e.concept, "GET", "/concepts/%s/blast-radius", ""},
		{e.concept, "GET", "/concepts/%s/observations", ""},
		{e.concept, "GET", "/concepts/%s/comments", ""},
		{e.concept, "GET", "/context/concepts/%s/projects", ""},
		{e.concept, "PUT", "/concepts/%s", concept},
		{e.concept, "DELETE", "/concepts/%s", ""},
		{e.concept, "POST", "/concepts/%s/widen", ""},
		{e.concept, "POST", "/concepts/%s/relations", `{"target_id":"c-open","relation_type":"RELATED"}`},
		{e.concept, "POST", "/concepts/%s/observations", `{"kind":"competitor","quote":"Feedly"}`},
		{e.concept, "POST", "/concepts/%s/comments", `{"body":"Mine now"}`},
		{e.concept, "POST", "/concepts/%s/comments/" + e.comment + "/resolve", ""},
		{e.concept, "DELETE", "/concepts/%s/comments/" + e.comment, ""},
		{e.concept, "DELETE", "/concepts/%s/observations/" + e.observation, ""},
		// Named beside a concept the caller may view.
		{e.comment, "POST", "/concepts/c-open/comments/%s/resolve", ""},
		{e.comment, "DELETE", "/concepts/c-open/comments/%s", ""},
		{e.observation, "DELETE", "/concepts/c-open/observations/%s", ""},
		{e.changeset, "GET", "/changesets/%s", ""},
		{e.changeset, "PATCH", "/changesets/%s", `{"name":"Mine now"}`},
		{e.changeset, "POST", "/changesets/%s/ops", op},
		{e.changeset, "DELETE", "/changesets/%s/ops/1", ""},
		{e.changeset, "GET", "/changesets/%s/blast-radius", ""},
		{e.changeset, "GET", "/changesets/%s/pilots/" + e.pid + "/main/findings", ""},
		{e.changeset, "POST", "/changesets/%s/pilots", `{"project_id":"` + e.pid + `","stream":"main"}`},
		{e.changeset, "DELETE", "/changesets/%s/pilots/" + e.pid + "/main", ""},
		{e.changeset, "POST", "/changesets/%s/submit", ""},
		{e.changeset, "POST", "/changesets/%s/approve", ""},
		{e.changeset, "POST", "/changesets/%s/reject", ""},
		{e.changeset, "POST", "/changesets/%s/merge", ""},
		{e.changeset, "POST", "/changesets/%s/abandon", ""},
	}
}

// ofProject are the routes that name a thing under a project (/:ws/:id).
func (e *thingsEnv) ofProject() []thingRequest {
	rule := `{"name":"Mine","trigger":"push.completed","actions":[{"type":"notify"}],"enabled":false}`
	return []thingRequest{
		{e.rule, "PUT", "/automations/%s", rule},
		{e.rule, "PATCH", "/automations/%s/toggle", `{"enabled":false}`},
		{e.rule, "DELETE", "/automations/%s", ""},
		{e.run, "GET", "/automations/runs/%s", ""},
		{e.run, "GET", "/automations/runs/%s/steps", ""},
		{e.run, "GET", "/automations/runs/%s/steps/s1/logs", ""},
		{e.run, "GET", "/automations/runs/%s/events", ""},
		{e.run, "POST", "/automations/runs/%s/cancel", ""},
		{e.flow, "GET", "/flows/%s", ""},
		{e.flow, "DELETE", "/flows/%s", ""},
		{e.activity, "GET", "/feed/%s/decisions", ""},
		{e.activity, "GET", "/feed/%s/touched", ""},
		{e.collection, "GET", "/collections/main/%s", ""},
		{e.collection, "PUT", "/collections/main/%s", `{"name":"Mine"}`},
		{e.collection, "POST", "/collections/main/%s/items", ""},
		{e.collection, "GET", "/collections/main/%s/preview/index", ""},
		{e.collection, "DELETE", "/collections/main/%s", ""},
		{e.asset, "GET", "/assets/main/%s", ""},
		{e.asset, "GET", "/assets/main/%s/variants", ""},
		{e.asset, "DELETE", "/assets/main/%s", ""},
		{e.item, "GET", "/review-queue/main/%s", ""},
		{e.item, "POST", "/review-queue/main/%s/decide", `{"decision":"approve"}`},
		{e.item, "POST", "/review-queue/main/%s/assign", `{"user_id":"someone"}`},
		{e.item, "POST", "/review-queue/main/%s/split", `{"occurrence_ids":["1"]}`},
		{e.proposal, "POST", "/source-proposals/%s/decide", `{"decision":"approve"}`},
		{e.convergence, "GET", "/convergence/runs/%s", ""},
		{e.convergence, "GET", "/convergence/runs/%s/events", ""},
		{e.convergence, "POST", "/convergence/runs/%s/cancel", ""},
	}
}

const noSuchThing = "no-such-thing"

// requestReference is the id of the request an error names.
var requestReference = regexp.MustCompile(`"reference":"[^"]*"`)

// assertAnsweredAlike checks that two answers differ in nothing but the id
// asked for, so the caller cannot tell the thing that is there from the one
// that is gone.
func assertAnsweredAlike(t *testing.T, gone *httptest.ResponseRecorder, goneID string, there *httptest.ResponseRecorder, id string) {
	t.Helper()
	body := func(rec *httptest.ResponseRecorder) string {
		return requestReference.ReplaceAllString(rec.Body.String(), `"reference":""`)
	}
	assert.Equal(t, gone.Code, there.Code, there.Body.String())
	assert.Equal(t, strings.ReplaceAll(body(gone), goneID, id), body(there))
}

// A member whose role holds every permission in the workspace, and who is shut
// out of one project, gets for a thing of that project what they get for an id
// that does not exist, on every route that takes the id. Nothing they send
// changes the thing.
func TestThings_OfAProjectOutOfViewDoNotExist(t *testing.T) {
	for name, denied := range map[string]platauth.Permission{
		"denied everything there": platauth.PermAll,
		"denied viewing it":       platauth.PermViewContent,
	} {
		t.Run(name, func(t *testing.T) {
			env := newThingsEnv(t)
			require.NoError(t, env.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
				WorkspaceID: env.wsID, ProjectID: env.feeds, SubjectType: platauth.DenySubjectUser,
				SubjectID: env.userID(t, "member"), DeniedPerms: denied,
			}))

			same := func(t *testing.T, r thingRequest, prefix string) {
				t.Helper()
				there := env.ask(t, "member", r.method, prefix+fmt.Sprintf(r.path, r.id), r.body)
				gone := env.ask(t, "member", r.method, prefix+fmt.Sprintf(r.path, noSuchThing), r.body)
				assertAnsweredAlike(t, gone, noSuchThing, there, r.id)
			}
			for _, r := range env.ofWorkspace() {
				t.Run(r.method+" "+r.path, func(t *testing.T) {
					same(t, r, "")
					if r.path != "/concepts/%s" || r.method != http.MethodDelete { // deleting a concept is refused for every id
						assert.Equal(t, http.StatusNotFound, env.ask(t, "member", r.method, fmt.Sprintf(r.path, r.id), r.body).Code)
					}
				})
			}
			// A thing is not reached beside another project either, and the
			// project itself refuses the member.
			for _, r := range env.ofProject() {
				t.Run(r.method+" "+r.path, func(t *testing.T) {
					same(t, r, "/"+env.pid)
					if denied == platauth.PermAll {
						rec := env.ask(t, "member", r.method, "/"+env.feeds+fmt.Sprintf(r.path, r.id), r.body)
						assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
					}
				})
			}
			applied := "/projects/%s/recipe-changes/" + env.change + "/applied"
			assert.Equal(t, http.StatusNotFound, env.ask(t, "member", "POST", fmt.Sprintf(applied, env.pid), "").Code)

			bulk := env.ask(t, "member", "POST", "/translation-memory/bulk-delete",
				`{"ids":["`+env.entry+`"],"revisions":{"`+env.entry+`":"1"}}`)
			gone := env.ask(t, "member", "POST", "/translation-memory/bulk-delete",
				`{"ids":["`+noSuchThing+`"],"revisions":{"`+noSuchThing+`":"1"}}`)
			assert.JSONEq(t, strings.ReplaceAll(gone.Body.String(), noSuchThing, env.entry), bulk.Body.String())
			batch := env.ask(t, "member", "GET", "/connectors/status?ids=bound,shared", "")
			require.Equal(t, http.StatusOK, batch.Code, batch.Body.String())
			assert.Contains(t, batch.Body.String(), `"unknown":["bound"]`)

			for _, r := range append(env.ofWorkspace(), env.ofProject()...) {
				if r.method != http.MethodGet || strings.HasSuffix(r.path, "/events") || strings.Contains(r.path, "c-open") {
					continue
				}
				prefix := ""
				if r.id != env.task && r.id != env.job && r.id != "bound" && r.id != env.concept && r.id != env.changeset {
					prefix = "/" + env.feeds
				}
				if strings.HasSuffix(r.path, "/preview/index") {
					continue // the collection declares no preview
				}
				rec := env.ask(t, "owner", r.method, prefix+fmt.Sprintf(r.path, r.id), "")
				assert.Equal(t, http.StatusOK, rec.Code, r.path+": "+rec.Body.String())
				assert.NotContains(t, rec.Body.String(), "Mine", r.path)
			}
			entry := env.ask(t, "owner", "GET", "/translation-memory?project_id="+env.feeds, "")
			assert.Contains(t, entry.Body.String(), "Inédit")
			assert.Equal(t, 2, env.conn.lists+env.conn.probes, "the owner's own read of the content, and their probe")
		})
	}
}

// A project named in a query parameter or a body answers a caller who may not
// view it as one that does not exist.
func TestNamedProject_OutOfViewDoesNotExist(t *testing.T) {
	env := newThingsEnv(t)
	require.NoError(t, env.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: env.wsID, ProjectID: env.feeds, SubjectType: platauth.DenySubjectUser,
		SubjectID: env.userID(t, "member"), DeniedPerms: platauth.PermAll,
	}))
	for _, r := range []thingRequest{
		{"", "GET", "/tasks?project_id=%s", ""},
		{"", "GET", "/tasks/counts?project_id=%s", ""},
		{"", "GET", "/activities?project_id=%s", ""},
		{"", "GET", "/concepts?project=%s", ""},
		{"", "GET", "/translation-memory?project_id=%s", ""},
		{"", "GET", "/events?project=%s", ""},
		{"", "POST", "/jobs/translate", `{"project_id":"%s","item_name":"en.json","target_locale":"fr"}`},
		{"", "POST", "/tasks", `{"project_id":"%s","title":"Review"}`},
		{"", "POST", "/concepts", `{"project_id":"%s","terms":[{"text":"feed","locale":"en"}]}`},
		{"", "POST", "/translation-memory", `{"project_id":"%s","source":"a","target":"b","source_locale":"en","target_locale":"fr"}`},
		{"", "POST", "/connectors", `{"type":"counting","config":{"id":"new","project_id":"%s"}}`},
		{"", "POST", "/connectors/shared/fetch", `{"project_id":"%s"}`},
	} {
		t.Run(r.method+" "+r.path, func(t *testing.T) {
			ask := func(project string) *httptest.ResponseRecorder {
				return env.ask(t, "member", r.method, strings.Replace(r.path, "%s", project, 1), strings.Replace(r.body, "%s", project, 1))
			}
			there, gone := ask(env.feeds), ask(noSuchThing)
			assert.Equal(t, http.StatusNotFound, there.Code, there.Body.String())
			assertAnsweredAlike(t, gone, noSuchThing, there, env.feeds)
			if !strings.HasPrefix(r.path, "/events") { // a stream answers until its reader leaves
				assert.NotContains(t, []int{http.StatusForbidden, http.StatusNotFound}, ask(env.pid).Code)
			}
		})
	}
}

// A person who may manage the content memory in the workspace, and only view
// one project, changes no entry of that project.
func TestMemoryEntry_ChangeNeedsThePermissionOnItsProject(t *testing.T) {
	env := newThingsEnv(t)
	require.NoError(t, env.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: env.wsID, ProjectID: env.feeds, SubjectType: platauth.DenySubjectUser,
		SubjectID: env.userID(t, "member"), DeniedPerms: platauth.PermManageMemory,
	}))
	entry := `"source":"a","target":"b","source_locale":"en","target_locale":"fr"`
	for _, r := range []thingRequest{
		{env.entry, "PUT", "/translation-memory/%s", `{` + entry + `,"base_revision":"1"}`},
		{env.entry, "DELETE", "/translation-memory/%s?base_revision=1", ""},
	} {
		rec := env.ask(t, "member", r.method, fmt.Sprintf(r.path, r.id), r.body)
		assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	}
	rec := env.ask(t, "member", "POST", "/translation-memory", `{"project_id":"`+env.feeds+`",`+entry+`}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = env.ask(t, "member", "POST", "/translation-memory/bulk-delete",
		`{"ids":["`+env.entry+`"],"revisions":{"`+env.entry+`":"1"}}`)
	assert.Contains(t, rec.Body.String(), "insufficient project permissions")
	rec = env.ask(t, "member", "POST", "/translation-memory", `{"project_id":"`+env.pid+`",`+entry+`}`)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}
