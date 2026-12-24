package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// mcpAnswer is what an MCP client reads: the HTTP status, and the text of a
// tool's result or of the protocol's error.
type mcpAnswer struct {
	status  int
	failed  bool
	text    string
	body    string
	session string
	// request is the ID the server gave the request.
	request string
}

// mcpAsk sends one JSON-RPC request to the endpoint. The statement it sends at
// that position fails. The tools of a session run under the context of the
// request that opened it, so every request of a session is given the same fault.
func mcpAsk(ctx context.Context, t *testing.T, h http.Handler, f *storeFault, bearer, session, method string, params any, at int64) (mcpAnswer, int64) {
	t.Helper()
	f.sent.Store(0)
	f.at.Store(at)
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/mcp/", strings.NewReader(string(body)))
	req = req.WithContext(context.WithValue(ctx, storeFaultKey{}, f))
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	a := mcpAnswer{status: rec.Code, body: rec.Body.String(), session: rec.Header().Get("Mcp-Session-Id"), request: rec.Header().Get(observe.RequestIDHeader)}
	if method == "initialize" && a.session != "" {
		t.Cleanup(func() {
			f.at.Store(0)
			end := httptest.NewRequest(http.MethodDelete, "/mcp/", nil)
			end.Header.Set("Authorization", "Bearer "+bearer)
			end.Header.Set("Mcp-Session-Id", a.session)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, end)
			assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
		})
	}
	for line := range strings.Lines(a.body) {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok || strings.TrimSpace(data) == "" {
			continue
		}
		var msg struct {
			Error  *struct{ Message string }
			Result *struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		require.NoError(t, json.Unmarshal([]byte(data), &msg), data)
		switch {
		case msg.Error != nil:
			a.failed, a.text = true, msg.Error.Message
		case msg.Result != nil && msg.Result.IsError:
			a.failed = true
			for _, c := range msg.Result.Content {
				a.text += c.Text
			}
		}
	}
	return a, f.sent.Load()
}

// TestMCP_AStoreThatFailsIsNotAnAnswer calls every tool, resource and prompt of
// the endpoint with each statement it sends failing in turn. An assistant that
// reads "not found" or "not permitted" gives up or does something else, and one
// that reads a refused token has its person sign in again. So a read that
// failed is answered as one, and what the store said stays in the log.
func TestMCP_AStoreThatFailsIsNotAnAnswer(t *testing.T) {
	db := newFaultyDB(t)
	w := newReviewQueueWorkspaceOn(t, db)
	ctx := t.Context()
	srv := w.srv
	srv.FlowDefStore = bstore.NewFlowDefStore(db.DB)
	srv.ConnectorConfigStore = bstore.NewConnectorConfigStore(db.DB, connectorTestCipher(t))
	blocks, err := srv.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: w.alpha, Stream: "main", ItemName: "zz-review.md"})
	require.NoError(t, err)
	i := slices.IndexFunc(blocks, func(b *venue.StoredBlock) bool { return strings.HasPrefix(b.SourceText(), "Press ") })
	require.GreaterOrEqual(t, i, 0)
	block, de := blocks[i].Block, model.Variant("de")
	voices, err := srv.voiceIn(w.wsID).ListProfiles(ctx, w.wsID)
	require.NoError(t, err)
	require.NotEmpty(t, voices)
	voice := voices[0].ID
	branches, ok := srv.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok)
	require.NoError(t, branches.CreateStream(ctx, &platstore.Stream{ProjectID: w.alpha, Name: "work", Parent: "main"}))
	srv.ConnectorReg.Register("counting", venueconn.CategoryCMS, func(cfg map[string]string) (platconn.IntegrationConnector, error) {
		return &namedConnector{callCountingConnector: &callCountingConnector{}, id: cfg["id"]}, nil
	})
	shared := map[string]string{"id": "c1"}
	_, err = srv.Services.Connector.AddConnector(w.wsID, "counting", maps.Clone(shared))
	require.NoError(t, err)
	_, err = srv.ConnectorConfigStore.Upsert(ctx, &bstore.ConnectorConfig{ID: "c1", WorkspaceID: w.wsID, Type: "counting", Config: shared})
	require.NoError(t, err)
	ms, err := srv.newMCPServer()
	require.NoError(t, err)
	e := echo.New()
	e.Use(observe.RequestIDMiddleware())
	ms.RegisterRoutes(e)

	ws, project := w.wsID, w.alpha
	calls := map[string]map[string]any{
		"list_projects":          {},
		"create_project":         {"workspace_id": ws, "name": "New", "source_language": "en", "target_languages": []string{"fr"}},
		"get_project":            {"project_id": project},
		"update_project":         {"project_id": project, "name": "Alpha", "target_languages": []string{"fr", "de"}},
		"list_blocks":            {"project_id": project, "item_name": "zz-review.md"},
		"get_block":              {"project_id": project, "block_id": block.ID, "stream": "main"},
		"read_blocks":            {"project_id": project, "doc": "zz-review.md"},
		"describe_format":        {"project_id": project, "format": "markdown"},
		"apply_edits":            {"project_id": project, "schema": "kapi.change/v1", "mode": "preview", "ops": []map[string]any{{"op": "set_content", "at": map[string]any{"doc": "zz-review.md", "block": block.ID, "edition": "de"}, "if_match": model.EditionRevision(block, de), "text": "Eins {save}"}}},
		"create_version":         {"project_id": project, "label": "v1"},
		"list_streams":           {"project_id": project},
		"diff_streams":           {"project_id": project, "stream_name": "work"},
		"merge_stream":           {"project_id": project, "stream_name": "work", "dry_run": true},
		"list_flows":             {"project_id": project},
		"run_flow":               {"project_id": project, "flow_name": "pseudo-translate", "target_locale": "fr"},
		"get_flow_status":        {"job_id": "x"},
		"connector_pull":         {"workspace_id": ws, "project_id": project, "connector_id": "c1"},
		"connector_status":       {"workspace_id": ws, "connector_id": "c1"},
		"tm_search":              {"workspace_id": ws, "text": "Two", "source_locale": "en", "target_locale": "fr"},
		"tm_import":              {"workspace_id": ws, "source_locale": "en", "target_locale": "fr", "entries": []map[string]any{{"source": "One", "target": "Un"}, {"source": "Two", "target": "Deux"}}},
		"term_search":            {"workspace_id": ws, "query": "work"},
		"term_add":               {"workspace_id": ws, "terms": []map[string]any{{"term": "ledger", "locale": "en"}, {"term": "Kapi", "locale": "en", "do_not_translate": true}}},
		"list_profiles":          {"workspace_id": ws},
		"get_voice_guide":        {"workspace_id": ws, "profile_id": voice},
		"check_vocabulary":       {"workspace_id": ws, "profile_id": voice, "text": "Utilise it"},
		"score_voice_compliance": {"project_id": project, "profile_id": voice, "text": "Utilise it"},
		"suggest_corrections":    {"project_id": project, "profile_id": voice, "text": "Utilise it"},
		"rewrite_in_voice":       {"project_id": project, "profile_id": voice, "text": "Utilise it"},
		"get_suggested_rules":    {"workspace_id": ws, "profile_id": voice},
		"promote_rule":           {"workspace_id": ws, "profile_id": voice, "term": "utilise", "replacement": "use", "project_id": project},
		"evaluate_rule":          {"project_id": project, "term": "utilise", "replacement": "use"},
	}
	type ask struct {
		name, method string
		params       any
	}
	var asks []ask

	bearer, fault := w.owner(), &storeFault{}
	hello := map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "sweep", "version": "1"},
	}
	opened, _ := mcpAsk(ctx, t, e, fault, bearer, "", "initialize", hello, 0)
	require.Equal(t, http.StatusOK, opened.status, opened.body)
	list := func(method, key string) []map[string]any {
		a, _ := mcpAsk(ctx, t, e, fault, bearer, opened.session, method, map[string]any{}, 0)
		_, data, ok := strings.Cut(a.body, "data: ")
		require.True(t, ok, a.body)
		var got struct{ Result map[string]json.RawMessage }
		require.NoError(t, json.NewDecoder(strings.NewReader(data)).Decode(&got))
		var items []map[string]any
		require.NoError(t, json.Unmarshal(got.Result[key], &items), a.body)
		require.NotEmpty(t, items)
		return items
	}
	for _, tool := range list("tools/list", "tools") {
		name := tool["name"].(string)
		args, ok := calls[name]
		require.True(t, ok, "say here what a call of %s sends", name)
		asks = append(asks, ask{name, "tools/call", map[string]any{"name": name, "arguments": args}})
	}
	// A branch merges only while its parent stands where it began, and other
	// calls write to the parent.
	merge := slices.IndexFunc(asks, func(a ask) bool { return a.name == "merge_stream" })
	require.GreaterOrEqual(t, merge, 0)
	asks[0], asks[merge] = asks[merge], asks[0]
	for _, r := range list("resources/templates/list", "resourceTemplates") {
		uri := strings.NewReplacer("{workspace}", ws, "{id}", voice).Replace(r["uriTemplate"].(string))
		asks = append(asks, ask{uri, "resources/read", map[string]any{"uri": uri}})
	}
	for _, p := range list("prompts/list", "prompts") {
		asks = append(asks, ask{"prompt " + p["name"].(string), "prompts/get", map[string]any{
			"name": p["name"], "arguments": map[string]string{"workspace_id": ws, "profile_id": voice, "text": "Hi", "draft": "Hi", "topic": "Hi"},
		}})
	}

	for _, a := range asks {
		normal, statements := mcpAsk(ctx, t, e, fault, bearer, opened.session, a.method, a.params, 0)
		if normal.failed {
			t.Errorf("%s has to answer here: the sweep proves something only for a call that does. It says %q", a.name, normal.text)
		}
		for at := int64(1); at <= statements; at++ {
			got, _ := mcpAsk(ctx, t, e, fault, bearer, opened.session, a.method, a.params, at)
			where := fmt.Sprintf("%s, statement %d of %d", a.name, at, statements)
			assert.NotContains(t, got.body, "ledger_secret", where)
			assert.False(t, got.status >= 400 && got.status < 500, "%s answers %d: %s", where, got.status, got.body)
			if !normal.failed && got.failed {
				assert.Contains(t, got.text, "again", "%s is a failure, and asks for another try", where)
				if !strings.HasPrefix(got.text, `{"schema"`) { // a change result words its own errors
					assert.Contains(t, got.text, "(reference "+got.request+")", "%s names its own request", where)
				}
			}
		}
	}

	// An API token is read on every request. One that could not be read is no
	// refused token, which a client would forget.
	minted, token, err := srv.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{UserID: w.ownerID, WorkspaceID: ws, Name: "sweep", ScopesJSON: `["*"]`})
	require.NoError(t, err)
	exchanged, err := srv.AuthStore.GetUser(ctx, w.ownerID)
	require.NoError(t, err)
	jwt, err := platauth.GenerateExchangedToken(exchanged, minted, srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	for name, bearer := range map[string]string{"an API token": token, "a token exchanged for one": jwt} {
		normal, statements := mcpAsk(ctx, t, e, fault, bearer, "", "initialize", hello, 0)
		require.Equal(t, http.StatusOK, normal.status, "%s: %s", name, normal.body)
		require.Positive(t, statements, name)
		for at := int64(1); at <= statements; at++ {
			got, _ := mcpAsk(ctx, t, e, fault, bearer, "", "initialize", hello, at)
			assert.NotContains(t, got.body, "ledger_secret", "%s, statement %d", name, at)
			if got.status != http.StatusOK {
				assert.Equal(t, http.StatusInternalServerError, got.status, "%s, statement %d of %d: %s", name, at, statements, got.body)
				assert.Contains(t, got.body, "again")
			}
		}
	}
	refused, _ := mcpAsk(ctx, t, e, fault, token+"x", "", "initialize", hello, 0)
	assert.Equal(t, http.StatusUnauthorized, refused.status, refused.body)
}
