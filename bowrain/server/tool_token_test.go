package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
)

// serve sends one request to the server's routes with a bearer token.
func serve(t *testing.T, srv *Server, method, target, bearer string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		rd = bytes.NewReader(raw)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, req)
	return rec
}

// mintTool mints a tool token for test-user in workspace test-ws.
func mintTool(t *testing.T, srv *Server, tool string) (id, plaintext string) {
	t.Helper()
	tok, plaintext, err := srv.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
		UserID: "test-user", WorkspaceID: "test-ws", Name: "Dogfood Sync", ToolName: tool,
	})
	require.NoError(t, err)
	assert.Equal(t, "test-user", tok.IssuedBy)
	return tok.ID, plaintext
}

// A push under a tool token is recorded as the tool's, issued by the member,
// in the ledger, the feed and the audit event, whatever actor the client
// wrote; the member keeps the tool's work in the context deck, and the tool
// token is refused every review action.
func TestToolToken_PushIsTheToolsAndTheIssuerReviewsIt(t *testing.T) {
	srv, owner, stopRecorder := feedServer(t)
	ctx := t.Context()
	tokenID, toolToken := mintTool(t, srv, "dogfood-sync")

	recorded := make(chan platev.Event, 4)
	srv.EventBus.Subscribe(platev.EventContextRecorded, func(ev platev.Event) { recorded <- ev })

	// The desktop names a person, "asgeir", as the actor of what it observed.
	d := newDesktop(t, "site")
	observed := d.observe(t, "use", "utilise")
	r := &routeRemote{h: srv.GetEcho(), base: "/api/v1/test/p-feed/context/objects", bearer: toolToken}
	require.NoError(t, r.Put(ctx, d.push(t)...))

	t.Run("the stored segment names the tool, its token and the issuer", func(t *testing.T) {
		cos, ok := srv.contextObjects()
		require.True(t, ok)
		names, err := cos.ListContextObjects(ctx, "p-feed", workspace.RemoteLogDir)
		require.NoError(t, err)
		require.NotEmpty(t, names)
		obj, err := cos.GetContextObject(ctx, "p-feed", names[0])
		require.NoError(t, err)
		assert.Equal(t, platstore.Pusher{UserID: "test-user", Tool: "dogfood-sync", TokenID: tokenID}, obj.PushedBy)
	})

	t.Run("the ledger reads the operation as the tool's, not the client's claim", func(t *testing.T) {
		ledger, err := srv.ContextLedger(ctx, "p-feed", testMember("test-user"))
		require.NoError(t, err)
		records, err := ledger.Records(ctx, contextop.Filter{})
		require.NoError(t, err)
		require.Len(t, records, 1)
		assert.Equal(t, observed.ID, records[0].ID)
		assert.Equal(t, optypes.Actor{Kind: optypes.ActorTool, Name: "dogfood-sync", OnBehalfOf: "Test"}, records[0].Actor)
	})

	t.Run("the audit event names the tool and its token", func(t *testing.T) {
		select {
		case ev := <-recorded:
			assert.Equal(t, "test-user", ev.Actor, "the event's actor is the issuer")
			assert.Equal(t, "tool", ev.Data["actor_kind"])
			assert.Equal(t, "dogfood-sync", ev.Data["actor_name"])
			assert.Equal(t, tokenID, ev.Data["token_id"])
		case <-time.After(5 * time.Second):
			t.Fatal("no context.recorded event")
		}
	})

	t.Run("the feed shows the tool on behalf of the issuer", func(t *testing.T) {
		stopRecorder()
		code, feed := getFeed(t, srv, owner, "p-feed", nil)
		require.Equal(t, http.StatusOK, code)
		entries := entriesByKind(feed)[string(bstore.FeedKindContextChange)]
		require.NotEmpty(t, entries)
		e := entries[0]
		assert.Equal(t, "tool", e.Actor.Kind)
		assert.Equal(t, "dogfood-sync", e.Actor.Name)
		require.NotNil(t, e.OnBehalfOf)
		assert.Equal(t, "test-user", e.OnBehalfOf.ID)
		assert.Equal(t, "Test", e.OnBehalfOf.Name)
	})

	var card contextDeckCard
	t.Run("the issuer is offered a keep on the tool's work as agent-authored", func(t *testing.T) {
		rec := serve(t, srv, http.MethodGet, "/api/v1/test/p-feed/context/deck", owner, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var deck contextDeckResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &deck))
		require.Len(t, deck.Cards, 1)
		card = deck.Cards[0]
		assert.Equal(t, "tool", card.Author.Kind)
		assert.Equal(t, "dogfood-sync", card.Author.Name)
		assert.Equal(t, "Test", card.Author.OnBehalfOf)
		assert.True(t, card.Author.AgentAuthored)
		assert.False(t, card.OwnWork)
		assert.Equal(t, contextop.BasisAgentAuthored, card.Basis)
		assert.Contains(t, card.Actions, deckActionKeep)
	})

	decide := contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: deckActionKeep}

	t.Run("the tool token's keep of a context card stands as a suggestion", func(t *testing.T) {
		rec := serve(t, srv, http.MethodPost, "/api/v1/test/p-feed/context/deck/decide", toolToken, decide)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		ledger, err := srv.ContextSettler("p-feed")
		require.NoError(t, err)
		r, err := ledger.Get(t.Context(), card.Item.ID)
		require.NoError(t, err)
		assert.NotEqual(t, optypes.StatusEstablished, r.Status, "a tool never decides: its keep waits for a person")
	})

	refusals := []struct {
		name   string
		method string
		target string
		body   any
	}{
		{"approve a change set", http.MethodPost, "/api/v1/test/changesets/cs-1/approve", map[string]string{}},
		{"reject a change set", http.MethodPost, "/api/v1/test/changesets/cs-1/reject", map[string]string{}},
		{"decide a review item", http.MethodPost, "/api/v1/test/p-feed/review-queue/main/item-1/decide", map[string]string{"decision": "approve"}},
		{"approve passing drafts", http.MethodPost, "/api/v1/test/p-feed/review/approve-passing", map[string]string{}},
	}
	for _, tt := range refusals {
		t.Run("the tool token may not "+tt.name, func(t *testing.T) {
			rec := serve(t, srv, tt.method, tt.target, toolToken, tt.body)
			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			var refusal ErrorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refusal))
			assert.Equal(t, toolTokenRefusedCode, refusal.Code)
		})
	}

	t.Run("the tool token mints no token", func(t *testing.T) {
		rec := serve(t, srv, http.MethodPost, "/api/v1/test/tokens", toolToken, map[string]string{"name": "More"})
		assert.NotEqual(t, http.StatusCreated, rec.Code)
	})

	t.Run("the issuer keeps the tool's work with their own sign-in", func(t *testing.T) {
		rec := serve(t, srv, http.MethodPost, "/api/v1/test/p-feed/context/deck/decide", owner, decide)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp contextDeckDecideResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, deckOutcomeKept, resp.Outcome)
	})
}

// Revoking a tool token stops the tool and leaves the issuer's sign-in alone.
func TestToolToken_RevocationStopsOnlyTheTool(t *testing.T) {
	srv, owner := newTestServer(t)
	tokenID, toolToken := mintTool(t, srv, "dogfood-sync")

	const target = "/api/v1/test/projects"
	require.Equal(t, http.StatusOK, serve(t, srv, http.MethodGet, target, toolToken, nil).Code, "the tool token works before revocation")

	require.NoError(t, srv.AuthStore.DeleteAPIToken(t.Context(), tokenID))

	assert.Equal(t, http.StatusUnauthorized, serve(t, srv, http.MethodGet, target, toolToken, nil).Code, "the revoked token is refused")
	assert.Equal(t, http.StatusOK, serve(t, srv, http.MethodGet, target, owner, nil).Code, "the issuer still signs in")
}

// A tool token is minted with a tool name over the HTTP route and listed with
// the tool and the member who issued it; the route revokes only a token of
// its own workspace.
func TestToolToken_MintListAndRevoke(t *testing.T) {
	srv, jwt, wsSlug := newTokenTestServer(t)

	t.Run("a name that is not a slug is refused", func(t *testing.T) {
		rec := serve(t, srv, http.MethodPost, "/api/v1/"+wsSlug+"/tokens", jwt,
			map[string]string{"name": "Dogfood Sync", "tool_name": "Dogfood Sync"})
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	rec := serve(t, srv, http.MethodPost, "/api/v1/"+wsSlug+"/tokens", jwt,
		map[string]string{"name": "Dogfood Sync", "tool_name": "dogfood-sync"})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created CreateTokenResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.Equal(t, "dogfood-sync", created.ToolName)
	assert.NotEmpty(t, created.IssuedBy)
	assert.True(t, strings.HasPrefix(created.Token, "bwt_"))

	rec = serve(t, srv, http.MethodGet, "/api/v1/"+wsSlug+"/tokens", jwt, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var listed []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listed))
	require.Len(t, listed, 1)
	assert.Equal(t, "dogfood-sync", listed[0]["tool_name"])
	assert.Equal(t, created.IssuedBy, listed[0]["issued_by"])
	assert.Equal(t, "Token User", listed[0]["issuer_name"])

	assert.Equal(t, http.StatusNotFound,
		serve(t, srv, http.MethodDelete, "/api/v1/"+wsSlug+"/tokens/not-a-token", jwt, nil).Code)
	assert.Equal(t, http.StatusNoContent,
		serve(t, srv, http.MethodDelete, "/api/v1/"+wsSlug+"/tokens/"+created.ID, jwt, nil).Code)
	assert.Equal(t, http.StatusUnauthorized,
		serve(t, srv, http.MethodGet, "/api/v1/"+wsSlug+"/tokens", created.Token, nil).Code,
		"the revoked tool token stops working")
	assert.Equal(t, http.StatusOK,
		serve(t, srv, http.MethodGet, "/api/v1/"+wsSlug+"/tokens", jwt, nil).Code,
		"the issuer's sign-in is untouched")
}

// A tool's push that carries a keep a person recorded is stored, and the keep
// stands as a suggestion: a tool never decides. When the person pushes the
// same keep with their own sign-in, it changes a governed term rule, so it
// waits for another member's review, and takes effect as the person's once
// approved: a judgement is upgraded, never downgraded.
func TestToolToken_PushCarryingAPersonsKeepIsUpgradedByThePerson(t *testing.T) {
	srv, owner := newTestServer(t)
	ctx := t.Context()
	p := &platstore.Project{
		Name: "ctx", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, p))
	_, toolToken := mintTool(t, srv, "dogfood-sync")

	d := newDesktop(t, "site")
	observed := d.observe(t, "use", "utilise")
	kept := d.keep(t, observed.ID)
	segments := d.push(t)
	base := "/api/v1/test/" + p.ID + "/context/objects"

	tool := &routeRemote{h: srv.GetEcho(), base: base, bearer: toolToken}
	require.NoError(t, tool.Put(ctx, segments...))
	cos, ok := srv.contextObjects()
	require.True(t, ok)
	suggested := suggestedOps(t, cos, p.ID)
	assert.True(t, suggested[kept], "a tool's keep is a suggestion")
	assert.False(t, suggested[observed.ID], "the observation is no decision")

	person := &routeRemote{h: srv.GetEcho(), base: base, bearer: owner}
	require.NoError(t, person.Put(ctx, segments...))
	assert.True(t, suggestedOps(t, cos, p.ID)[kept], "the person's push of the same keep waits for review")
	approveWaiting(t, srv, p.ID)
	assert.False(t, suggestedOps(t, cos, p.ID)[kept], "the approved keep is in force")

	// The ledger shows the person who sent the keep for review as its decider,
	// not the member who approved it, and
	// the tool that first pushed it as who recorded it.
	ledger, err := srv.ContextSettler(p.ID)
	require.NoError(t, err)
	rec, err := ledger.Get(ctx, kept)
	require.NoError(t, err)
	assert.Equal(t, optypes.ActorPerson, rec.Actor.Kind, "the person decided the keep")
	require.NotNil(t, rec.RecordedBy, "the first pusher is kept as who recorded it")
	assert.Equal(t, optypes.Actor{Kind: optypes.ActorTool, Name: "dogfood-sync", OnBehalfOf: rec.RecordedBy.OnBehalfOf}, *rec.RecordedBy)

	require.NoError(t, tool.Put(ctx, segments...))
	assert.False(t, suggestedOps(t, cos, p.ID)[kept], "the tool pushing it again never lowers it")
	rec, err = ledger.Get(ctx, kept)
	require.NoError(t, err)
	assert.Equal(t, optypes.ActorPerson, rec.Actor.Kind, "the tool's second push leaves the person as the decider")
}

// A push whose operation names a field twice, or whose content is not an
// object, is refused, and the ledger holds nothing of it. The ledger names who
// pushed what it holds.
func TestContextPush_RefusesAPayloadThatIsNotOneObject(t *testing.T) {
	srv, owner := newTestServer(t)
	ctx := t.Context()
	p := &platstore.Project{
		Name: "ctx", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, p))
	_, toolToken := mintTool(t, srv, "dogfood-sync")

	const (
		person = `{"kind":"person","name":"Somebody Else"}`
		agent  = `{"kind":"agent","name":"claude"}`
		tool   = `{"kind":"tool","name":"another-tool"}`
		text   = `,"subject":{"kind":"note","text":"Write studio."}}`
	)
	seq := time.Now()
	segment := func(payload string) (string, []byte) {
		seq = seq.Add(time.Millisecond)
		op := workspace.Op{
			ID: workspace.NewOpID(seq, ""), Project: "site", At: seq,
			Kind: contextop.OpKindPrefix + string(contextop.KindObserve), Payload: []byte(payload),
		}
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		return workspace.SegmentName("w1", op.ID), data
	}
	push := func(bearer, payload string) error {
		name, data := segment(payload)
		r := &routeRemote{h: srv.GetEcho(), base: "/api/v1/test/" + p.ID + "/context/objects", bearer: bearer}
		return r.Put(ctx, workspace.Object{Name: name, Data: data})
	}
	records := func() []contextop.Record {
		ledger, err := srv.ContextLedger(ctx, p.ID, testMember("test-user"))
		require.NoError(t, err)
		out, err := ledger.Records(ctx, contextop.Filter{})
		require.NoError(t, err)
		return out
	}

	for name, payload := range map[string]string{
		"an agent, then a person":    `{"actor":` + agent + `,"Actor":` + person + text,
		"a person, then an agent":    `{"Actor":` + person + `,"actor":` + agent + text,
		"an actor spelled apart":     `{"Actor":` + person + text,
		"who recorded it, then null": `{"actor":` + person + `,"recorded_by":` + tool + `,"recorded_By":null` + text,
		"null, then who recorded it": `{"actor":` + person + `,"recorded_By":null,"recorded_by":` + tool + text,
		"who recorded it":            `{"actor":` + person + `,"recorded_by":` + tool + text,
		"null":                       `null`,
		"a list":                     `[]`,
		"a number":                   `1`,
		"a text":                     `"a"`,
	} {
		for who, bearer := range map[string]string{"a member": owner, "a tool": toolToken} {
			t.Run(name+", pushed by "+who, func(t *testing.T) {
				require.Error(t, push(bearer, payload))
				for _, r := range records() {
					assert.Fail(t, "the ledger holds the operation", "by %+v, recorded by %+v", r.Actor, r.RecordedBy)
				}
			})
		}
	}

	require.NoError(t, push(owner, `{"actor":`+person+text))
	held := records()
	require.Len(t, held, 1)
	assert.Equal(t, optypes.Actor{Kind: optypes.ActorPerson, Name: "Test"}, held[0].Actor)
	assert.Nil(t, held[0].RecordedBy)
}

// The ledger reads past an operation of the log whose payload is no object.
func TestContextLedger_ReadsPastAPayloadThatIsNoObject(t *testing.T) {
	srv, owner := newTestServer(t)
	ctx := t.Context()
	p := &platstore.Project{
		Name: "ctx", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, p))
	remote := &routeRemote{h: srv.GetEcho(), base: "/api/v1/test/" + p.ID + "/context/objects", bearer: owner}
	d := newDesktop(t, "site")
	observed := d.observe(t, "use", "utilise")
	require.NoError(t, remote.Put(ctx, d.push(t)...))

	cos, ok := srv.contextObjects()
	require.True(t, ok)
	at := time.Now()
	for writer, pusher := range map[string]platstore.Pusher{
		"bytool":   {UserID: "test-user", Tool: "dogfood-sync", TokenID: "tok"},
		"bymember": platstore.Member("test-user"),
	} {
		at = at.Add(time.Millisecond)
		op := workspace.Op{
			ID: workspace.NewOpID(at, ""), Project: "site", At: at,
			Kind: contextop.OpKindPrefix + string(contextop.KindObserve), Payload: []byte(`null`),
		}
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		require.NoError(t, cos.PutContextObjects(ctx, p.ID, pusher, []platstore.ContextObject{{Name: workspace.SegmentName(writer, op.ID), Data: data}}))
	}
	srv.contextLogs.forget(p.ID)

	ledger, err := srv.ContextLedger(ctx, p.ID, testMember("test-user"))
	require.NoError(t, err)
	r, err := ledger.Get(ctx, observed.ID)
	require.NoError(t, err)
	assert.Equal(t, optypes.StatusSuggested, r.Status)
}

func TestRewrittenPayload_ThatIsNoObject(t *testing.T) {
	name := func() string { return "Test" }
	for _, payload := range []string{`null`, `[]`, `1`, `"a"`} {
		assert.Equal(t, payload, string(actAsTool([]byte(payload), "ci", name)))
		assert.Equal(t, payload, string(personAsPusher([]byte(payload), name)))
		assert.Equal(t, payload, string(decidedAs([]byte(payload), "u1", "Test")))
		_, err := stampActor([]byte(payload), optypes.Actor{Kind: optypes.ActorPerson, Name: "Test"})
		assert.Error(t, err, "the server records no such operation: %s", payload)
	}
}
