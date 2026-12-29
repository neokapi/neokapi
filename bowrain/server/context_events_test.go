package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/contextchange"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bevent "github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

// contextEventsServer is the full server over PostgreSQL with the audit
// logger, the activity recorder and a voice store wired as production wires
// them, served on a local listener. It returns the server, its URL and the
// owner's token for workspace "test" (id "test-ws").
func contextEventsServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	srv, token := newTestServer(t)
	consumeContextEvents(t, srv)
	vs, err := voicepg.NewPostgresVoiceStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	srv.VoiceStore = vs
	hs := httptest.NewServer(srv.GetEcho())
	t.Cleanup(hs.Close)
	return srv, hs.URL, token
}

// consumeContextEvents wires srv's audit logger and activity recorder over
// PostgreSQL, for drainContext to read after.
func consumeContextEvents(t *testing.T, srv *Server) {
	t.Helper()
	db := auditTestDB(t, srv)
	srv.ActivityStore = bstore.NewActivityStore(db)
	c := &contextConsumers{srv: srv, db: db}
	c.start()
	t.Cleanup(c.stop)
	contextFeeds.Store(srv, c)
	t.Cleanup(func() { contextFeeds.Delete(srv) })
}

// contextConsumers are the audit logger and the activity recorder a context
// events test reads from. drain returns once both have handled every event
// published so far, because the channel bus returns from Unsubscribe only
// then, and starts them again for the events still to come. A test reads
// after drain rather than polling against a deadline: under the full suite
// the consumers share one database with every other test, and a poll that
// gave up after a few seconds failed while the handler was still writing.
type contextConsumers struct {
	srv      *Server
	db       *sql.DB
	recorder *bevent.ActivityRecorder
}

// contextFeeds holds each context events server's consumers.
var contextFeeds sync.Map

func (c *contextConsumers) start() {
	c.srv.AuditLogger = bevent.NewAuditLogger(c.db, c.srv.EventBus)
	c.recorder = bevent.NewActivityRecorder(c.srv.ActivityStore, c.srv.EventBus)
}

func (c *contextConsumers) stop() {
	c.recorder.Close()
	c.srv.AuditLogger.Close()
}

func (c *contextConsumers) drain() {
	c.stop()
	c.start()
}

// drainContext returns once srv's audit logger and activity recorder have
// handled every event published so far.
func drainContext(t *testing.T, srv *Server) {
	t.Helper()
	c, ok := contextFeeds.Load(srv)
	require.True(t, ok, "the server was not made by contextEventsServer")
	c.(*contextConsumers).drain()
}

// contextAudit returns the audit entry of type evType about resourceID, once
// every event published so far is handled, with its data decoded.
func contextAudit(t *testing.T, srv *Server, evType platev.EventType, resourceID string) (bevent.AuditEntry, map[string]string) {
	t.Helper()
	drainContext(t, srv)
	var found bevent.AuditEntry
	entries, err := srv.AuditLogger.QueryAuditLog(t.Context(), bevent.AuditQuery{WorkspaceID: "test-ws", EventType: string(evType), Limit: 100})
	require.NoError(t, err)
	held := false
	for _, e := range entries {
		if e.EventType == string(evType) && e.ResourceID == resourceID {
			found, held = e, true
			break
		}
	}
	require.True(t, held, "no %s audit entry about %s", evType, resourceID)
	data := map[string]string{}
	require.NoError(t, json.Unmarshal([]byte(found.Data), &data))
	return found, data
}

// contextActivity returns the context_change activity row about entityID in
// workspace "test", once every event published so far is handled.
func contextActivity(t *testing.T, srv *Server, entityID string) bstore.Activity {
	t.Helper()
	drainContext(t, srv)
	var found bstore.Activity
	res, err := srv.ActivityStore.List(t.Context(), bstore.ActivityQuery{WorkspaceID: "test-ws", Type: string(bstore.ActivityContextChanged), Limit: 100})
	require.NoError(t, err)
	held := false
	for _, a := range res.Activities {
		if a.EntityID == entityID {
			found, held = a, true
			break
		}
	}
	require.True(t, held, "no context activity about %s", entityID)
	assert.Equal(t, bstore.FeedKindContextChange, found.Kind)
	return found
}

// assertNamedByID checks that the audit log stores the member of an entry by the id
// only, and that the feed shows the name for the activity of the same change.
func assertNamedByID(t *testing.T, srv *Server, base, token string, entry bevent.AuditEntry, data map[string]string, a bstore.Activity) {
	t.Helper()
	assert.Equal(t, "test-user", entry.Actor)
	assert.NotContains(t, data, "actor_name")
	assert.NotContains(t, entry.Data, "Test", "the stored entry has no name")
	assert.Equal(t, "test-user", a.ActorID)

	status, body := rawRequest(t, http.MethodGet, base+"/api/v1/test/feed?limit=100", token, nil)
	require.Equal(t, http.StatusOK, status, string(body))
	var feed FeedResponse
	require.NoError(t, json.Unmarshal(body, &feed))
	i := slices.IndexFunc(feed.Entries, func(e FeedEntry) bool { return e.ID == a.ID })
	require.GreaterOrEqual(t, i, 0, "the feed has no entry %s: %s", a.ID, body)
	assert.Equal(t, FeedActor{ID: "test-user", Kind: "person", Name: "Test", Viewer: true}, feed.Entries[i].Actor)

	status, body = rawRequest(t, http.MethodGet, base+"/api/v1/test/audit-log?type="+entry.EventType, token, nil)
	require.Equal(t, http.StatusOK, status, string(body))
	var rows []auditRow
	require.NoError(t, json.Unmarshal(body, &rows))
	i = slices.IndexFunc(rows, func(r auditRow) bool { return r.ID == entry.ID })
	require.GreaterOrEqual(t, i, 0, "the audit log has no entry %d: %s", entry.ID, body)
	assert.Equal(t, "test-user", rows[i].Actor, "the page gets the name of a member by the id")
	assert.Empty(t, rows[i].Former)
}

// verifyAuditChain asks the server to verify the workspace's audit chain.
func verifyAuditChain(t *testing.T, base, token string) {
	t.Helper()
	status, body := rawRequest(t, http.MethodGet, base+"/api/v1/test/audit-log/verify", token, nil)
	require.Equal(t, http.StatusOK, status, string(body))
	var v bevent.ChainVerification
	require.NoError(t, json.Unmarshal(body, &v))
	assert.True(t, v.Valid, "the audit chain verifies: %+v", v)
	assert.Positive(t, v.Rows)
}

// A push of context objects publishes one context.recorded event for the
// operations the project did not hold: the audit log records it with the
// counts by item kind and operation, the activity recorder files one row,
// and a push of the same segment again changes nothing and publishes
// nothing.
func TestContextEvents_PushIsRecorded_Postgres(t *testing.T) {
	srv, base, token := contextEventsServer(t)
	pid := seedDecideParityIn(t, srv.ContentStore, "test-ws", func(pid string) workspace.Remote {
		return contextRemote(t, base, "test", pid, token)
	})

	entry, data := contextAudit(t, srv, platev.EventContextRecorded, pid)
	assert.Equal(t, "test-user", entry.Actor)
	assert.Equal(t, pid, entry.ProjectID)
	assert.Equal(t, contextchange.ResourceType, entry.ResourceType)
	assert.Equal(t, "push", data["source"])
	assert.Equal(t, "agent", data["actor_kind"], "a push holding an agent's operations is an agent's")
	assert.Equal(t, "s-parity", data["session"])
	assert.Equal(t, "codex@build-01", data["actor_name"], "the agent has its own name, and the member is the event's actor")
	assert.Equal(t, "7", data["count"])
	counts := platev.ParseContextChange(data).Counts
	assert.Equal(t, platev.ContextCounts{
		// The keep waits for review: the push proposed it.
		platev.ContextItemTermRule: {platev.ContextOpAdd: 4, platev.ContextOpPropose: 1},
		platev.ContextItemNote:     {platev.ContextOpAdd: 1},
		platev.ContextItemBinding:  {platev.ContextOpAdd: 1},
	}, counts)

	a := contextActivity(t, srv, "")
	assert.Equal(t, pid, a.ProjectID)
	assert.Equal(t, "test-user", a.ActorID)
	assert.Equal(t, "context", a.EntityType, "a change of several kinds names none")
	assert.Equal(t, "added 1 binding · added 1 note · added 4 term rules · proposed 1 term rule", a.Summary)

	// The same segment again holds nothing new.
	cos, ok := srv.contextObjects()
	require.True(t, ok)
	names, err := cos.ListContextObjects(t.Context(), pid, workspace.RemoteLogDir)
	require.NoError(t, err)
	// The server's own verdicts sit beside the pushed segment: the pushed keep
	// waited for review, and was approved.
	pushed := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return workspace.SegmentWriter(n) == admission.Writer })
	require.Len(t, pushed, 1)
	obj, err := cos.GetContextObject(t.Context(), pid, pushed[0])
	require.NoError(t, err)
	require.NoError(t, contextRemote(t, base, "test", pid, token).Put(t.Context(), workspace.Object{Name: pushed[0], Data: obj.Data}))
	verifyAuditChain(t, base, token)
	entries, err := srv.AuditLogger.QueryAuditLog(t.Context(), bevent.AuditQuery{WorkspaceID: "test-ws", EventType: string(platev.EventContextRecorded)})
	require.NoError(t, err)
	assert.Len(t, entries, 1, "a push of held operations records nothing")
}

// Each Decide answer publishes one context.recorded event about the
// suggestion it answered, with what the answer recorded counted.
func TestContextEvents_DecideIsRecorded_Postgres(t *testing.T) {
	srv, base, token := contextEventsServer(t)
	pid := seedDecideParityIn(t, srv.ContentStore, "test-ws", func(pid string) workspace.Remote {
		return contextRemote(t, base, "test", pid, token)
	})
	route := base + "/api/v1/test/" + pid + "/rules/main/decide"
	status, body := rawRequest(t, http.MethodGet, route, token, nil)
	require.Equal(t, http.StatusOK, status, string(body))
	var view screentypes.RulesDecideViewDTO
	require.NoError(t, json.Unmarshal(body, &view))
	var name, note, side screentypes.RuleDecisionDTO
	for _, d := range view.Decisions {
		switch d.Kind {
		case "name":
			name = d
		case "note":
			note = d
		case "disagreement":
			side = d
		}
	}
	require.NotEmpty(t, name.ID, "%+v", view.Decisions)
	require.NotEmpty(t, note.ID, "%+v", view.Decisions)
	require.NotEmpty(t, side.Options, "%+v", view.Decisions)

	decide := func(id, answer, form string) {
		raw, err := json.Marshal(ruleDecideRequest{ID: id, Answer: answer, Form: form})
		require.NoError(t, err)
		status, body := rawRequest(t, http.MethodPost, route, token, raw)
		require.Equal(t, http.StatusOK, status, string(body))
	}

	decide(name.ID, "keep", "Sign In")
	entry, data := contextAudit(t, srv, platev.EventContextRecorded, name.ID)
	assert.Equal(t, "decide", data["source"])
	assert.Equal(t, "person", data["actor_kind"])
	assert.Equal(t, "term_rule", data["item_kind"])
	assert.Equal(t, "keep", data["operation"])
	assert.Equal(t, name.ID, data["item_id"])
	assert.Equal(t, "1", data["count"])
	a := contextActivity(t, srv, name.ID)
	assert.Equal(t, pid, a.ProjectID)
	assert.Equal(t, "term_rule", a.EntityType)
	assert.Equal(t, "kept 1 term rule", a.Summary)
	assertNamedByID(t, srv, base, token, entry, data, a)

	employ := side.Options[len(side.Options)-1]
	decide(employ.ID, "keep", "")
	_, data = contextAudit(t, srv, platev.EventContextRecorded, employ.ID)
	assert.Empty(t, data["operation"], "an answer that keeps one side and drops another names no single operation")
	assert.Equal(t, platev.ContextCounts{
		platev.ContextItemTermRule: {platev.ContextOpKeep: 1, platev.ContextOpDrop: 1},
	}, platev.ParseContextChange(data).Counts)
	assert.Equal(t, "kept 1 term rule · dropped 1 term rule", contextActivity(t, srv, employ.ID).Summary)

	decide(note.ID, "drop", "")
	_, data = contextAudit(t, srv, platev.EventContextRecorded, note.ID)
	assert.Equal(t, "note", data["item_kind"])
	assert.Equal(t, "drop", data["operation"])
	assert.Equal(t, "dropped 1 note", contextActivity(t, srv, note.ID).Summary)

	verifyAuditChain(t, base, token)
}

// Decisions about voice rules and edits of a voice profile carry the context
// change they make, so the audit log records who decided what and the
// activity recorder files a context_change row for each.
func TestContextEvents_VoiceDecisionsAreRecorded_Postgres(t *testing.T) {
	srv, base, token := contextEventsServer(t)
	profile := &coreprofile.VoiceProfile{ID: "docs", Scope: "test-ws", Name: "Docs"}
	require.NoError(t, srv.VoiceStore.CreateProfile(t.Context(), profile))
	profiles := base + "/api/v1/test/voice-profiles/"
	route := profiles + profile.ID

	status, _ := rawRequest(t, http.MethodPost, profiles+"gone/reject-rule", token, []byte(`{"term":"utilize","replacement":"use"}`))
	assert.Equal(t, http.StatusNotFound, status, "a decision is about a voice of the workspace")
	status, _ = rawRequest(t, http.MethodGet, profiles+"gone/candidates", token, nil)
	assert.Equal(t, http.StatusNotFound, status)

	status, body := rawRequest(t, http.MethodPost, route+"/reject-rule", token, []byte(`{"term":"utilize","replacement":"use"}`))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = rawRequest(t, http.MethodPost, route+"/promote-rule", token, []byte(`{"term":"leverage","replacement":"use"}`))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = rawRequest(t, http.MethodPost, route+"/demote-rule", token, []byte(`{"term":"leverage"}`))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = rawRequest(t, http.MethodPatch, route, token, []byte(`{"changes":[{"field":"description","was":"","now":"Docs voice"}]}`))
	require.Equal(t, http.StatusOK, status, string(body))

	cases := []struct {
		evType  platev.EventType
		item    string
		kind    string
		op      string
		summary string
	}{
		{platev.EventVoiceRuleRejected, "utilize", "voice_rule", "drop", "dropped 1 voice rule"},
		{platev.EventVoiceRulePromoted, "leverage", "voice_rule", "keep", "kept 1 voice rule"},
		{platev.EventVoiceRuleDemoted, "leverage", "voice_rule", "retire", "retired 1 voice rule"},
		{platev.EventVoiceProfileUpdated, profile.ID, "voice_profile", "edit", "edited 1 voice profile"},
	}
	for _, tc := range cases {
		t.Run(string(tc.evType), func(t *testing.T) {
			entry, data := contextAudit(t, srv, tc.evType, profile.ID)
			assert.Equal(t, "voice", data["source"])
			assert.Equal(t, "person", data["actor_kind"])
			assert.Equal(t, tc.kind, data["item_kind"])
			assert.Equal(t, tc.op, data["operation"])
			assert.Equal(t, tc.item, data["item_id"])

			drainContext(t, srv)
			var found *bstore.Activity
			res, err := srv.ActivityStore.List(t.Context(), bstore.ActivityQuery{WorkspaceID: "test-ws", Type: string(bstore.ActivityContextChanged), Limit: 100})
			require.NoError(t, err)
			for i, a := range res.Activities {
				if a.EntityID == tc.item && a.Summary == tc.summary {
					found = &res.Activities[i]
					break
				}
			}
			require.NotNil(t, found, "no %q activity about %s", tc.summary, tc.item)
			assert.Empty(t, found.ProjectID, "a voice profile belongs to the workspace")
			assert.Equal(t, tc.kind, found.EntityType)
			assert.Equal(t, bstore.FeedKindContextChange, found.Kind)
			assertNamedByID(t, srv, base, token, entry, data, *found)
		})
	}
	verifyAuditChain(t, base, token)
}
