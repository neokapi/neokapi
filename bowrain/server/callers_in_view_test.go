package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// said is everything a tool call answers: its result, or its refusal.
func said(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return err.Error(), false
	}
	raw, err := json.Marshal(res)
	require.NoError(t, err)
	return string(raw), !res.IsError
}

// addVoice gives the server a voice store and the workspace a voice profile,
// and returns the profile's id.
func (e *thingsEnv) addVoice(t *testing.T) string {
	t.Helper()
	store, err := bvoice.NewPostgresVoiceStore(e.srv.ContentStore.(*bstore.PostgresStore).DB())
	require.NoError(t, err)
	e.srv.VoiceStore = store
	profile := &coreprofile.VoiceProfile{Name: "House", Scope: e.wsID}
	require.NoError(t, e.srv.VoiceStore.CreateProfile(t.Context(), profile))
	return profile.ID
}

// Every MCP tool and gRPC method that names a project answers a member who may
// not view its content as it answers for a project that does not exist, by id
// and by name, and a list holds the projects they may view.
func TestCallers_FindProjectsInView(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	env.ofTheGuide(t)
	voice := env.addVoice(t)
	sessions := map[string]*mcp.ClientSession{}
	for _, who := range []string{"member", "owner", "guest", "token"} {
		sessions[who] = mcpSession(t, env.srv, env.jwts[who])
	}
	for who, want := range map[string][]string{
		"member": {env.pid}, "guest": {env.pid}, "token": {env.pid}, "owner": {env.pid, env.feeds},
	} {
		assert.ElementsMatch(t, want, listedProjects(t, sessions[who]), who)
	}

	of := func(project string) map[string]map[string]any {
		return map[string]map[string]any{
			"get_project":            {"project_id": project},
			"update_project":         {"project_id": project, "name": "Mine"},
			"list_blocks":            {"project_id": project},
			"get_block":              {"project_id": project, "block_id": "b1"},
			"read_blocks":            {"project_id": project, "stream": "main", "doc": "en.json"},
			"list_streams":           {"project_id": project},
			"diff_streams":           {"project_id": project, "stream_name": "main"},
			"create_version":         {"project_id": project, "label": "v1"},
			"list_flows":             {"project_id": project},
			"run_flow":               {"project_id": project, "flow_name": "translate"},
			"connector_pull":         {"workspace_id": env.wsID, "project_id": project, "connector_id": "shared"},
			"score_voice_compliance": {"project_id": project, "profile_id": voice, "text": "Hello"},
			"suggest_corrections":    {"project_id": project, "profile_id": voice, "text": "Hello"},
			"rewrite_in_voice":       {"project_id": project, "profile_id": voice, "text": "Hello"},
			"promote_rule":           {"workspace_id": env.wsID, "profile_id": voice, "term": "dash", "project_id": project},
			"evaluate_rule":          {"project_id": project, "term": "dash"},
		}
	}
	unknown := of(noSuchThing)
	for _, project := range []string{env.feeds, "Feeds"} {
		for tool, args := range of(project) {
			for _, who := range []string{"member", "guest", "token"} {
				hidden, ok := said(t, sessions[who], tool, args)
				assert.False(t, ok, "%s, %s", who, tool)
				gone, _ := said(t, sessions[who], tool, unknown[tool])
				assert.Equal(t, strings.ReplaceAll(gone, noSuchThing, project), hidden, "%s, %s", who, tool)
			}
		}
	}
	for _, tool := range []string{"get_project", "list_streams", "list_flows", "score_voice_compliance"} {
		for _, who := range []string{"member", "guest", "token"} {
			answer, ok := said(t, sessions[who], tool, of(env.pid)[tool])
			assert.True(t, ok, "%s, %s: %s", who, tool, answer)
		}
		answer, ok := said(t, sessions["owner"], tool, of("Feeds")[tool])
		assert.True(t, ok, "%s: %s", tool, answer)
	}

	for who, want := range map[string]codes.Code{"member": codes.NotFound, "owner": codes.OK} {
		ctx := env.as(t.Context(), who)
		_, get := env.grpc.GetProject(ctx, &pb.GetProjectRequest{ProjectId: env.feeds})
		_, versions := env.grpc.ListVersions(ctx, &pb.ListVersionsRequest{ProjectId: env.feeds})
		assert.Equal(t, want, status.Code(get), who)
		assert.Equal(t, want, status.Code(versions), who)
		list, err := env.grpc.ListProjects(ctx, &pb.ListProjectsRequest{})
		require.NoError(t, err)
		assert.Len(t, list.Projects, map[string]int{"member": 1, "owner": 2}[who], who)
	}
	_, hidden := env.grpc.GetProject(env.as(t.Context(), "member"), &pb.GetProjectRequest{ProjectId: env.feeds})
	_, gone := env.grpc.GetProject(env.as(t.Context(), "member"), &pb.GetProjectRequest{ProjectId: noSuchThing})
	assert.Equal(t, gone.Error(), hidden.Error())
}

// A connector bound to a project out of view is unknown to every tool and
// method that takes one.
func TestCallers_FindConnectorsInView(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	session := mcpSession(t, env.srv, env.jwts["member"])
	for _, tool := range []string{"connector_status", "connector_pull", "connector_push"} {
		ask := func(id string) (string, bool) {
			return said(t, session, tool, map[string]any{"workspace_id": env.wsID, "project_id": env.pid, "connector_id": id})
		}
		if tool == "connector_status" {
			ask = func(id string) (string, bool) {
				return said(t, session, tool, map[string]any{"workspace_id": env.wsID, "connector_id": id})
			}
		}
		hidden, ok := ask("bound")
		assert.False(t, ok, tool)
		gone, _ := ask(noSuchThing)
		assert.Equal(t, strings.ReplaceAll(gone, noSuchThing, "bound"), hidden, tool)
		answer, ok := ask("shared")
		assert.True(t, ok, "%s: %s", tool, answer)
	}
	ctx := env.as(t.Context(), "member")
	_, hidden := env.grpc.PullContent(ctx, &pb.PullContentRequest{ProjectId: env.pid, ConnectorId: "bound"})
	_, gone := env.grpc.PullContent(ctx, &pb.PullContentRequest{ProjectId: env.pid, ConnectorId: noSuchThing})
	require.Error(t, hidden)
	assert.Equal(t, strings.ReplaceAll(gone.Error(), noSuchThing, "bound"), hidden.Error())
}

// What a caller reads of a workspace's terms and content memory, on MCP and in
// the editor, leaves out what belongs to projects they may not view.
func TestCallers_ReadTermsAndMemoryInView(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	ctx, srv := t.Context(), env.srv
	voice := env.addVoice(t)
	tb, err := srv.wsStores.getTerms(ctx, env.ws)
	require.NoError(t, err)
	for word, project := range map[string]string{"syndicate": env.feeds, "handbook": env.pid} {
		c := termtypes.Concept{ID: "rule-" + word, Terms: []termtypes.Term{
			{Text: word, Locale: "en", Status: model.TermForbidden}, {Text: "better " + word, Locale: "en", Status: model.TermPreferred},
		}}
		termscope.Limit(&c, project)
		require.NoError(t, tb.AddConcept(ctx, c))
	}
	tm, err := srv.wsStores.getMemory(ctx, env.ws)
	require.NoError(t, err)
	require.NoError(t, tm.Add(ctx, memory.Entry{
		ID: "entry-guide", ProjectID: env.pid, HintSrcLang: "en", CreatedAt: time.Now(), UpdatedAt: time.Now(),
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Unpublished"}}}, "fr": {{Text: &model.TextRun{Text: "Non publié"}}},
		},
	}))
	block := model.NewBlock("draft", "Unpublished")
	block.Translatable = true
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, env.pid, "main", "draft.json", []*model.Block{block}))
	stored, err := srv.ContentStore.(platstore.BlockWriteStore).ItemBlocks(ctx, env.pid, "main", "draft.json", []string{"draft"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	at := "/" + env.pid + "/blocks/main/" + stored[0].Block.ID

	text := "The syndicate wrote the handbook"
	type read struct {
		what   string
		answer func(who string) string
		shown  string // to the member and the owner
		hidden string // to the owner alone
		best   bool   // the read answers one entry, which may be either to the owner
	}
	rest := func(method, path, body string) func(string) string {
		return func(who string) string {
			rec := env.ask(t, who, method, path, body)
			require.Equal(t, 200, rec.Code, "%s: %s", path, rec.Body.String())
			return rec.Body.String()
		}
	}
	sessions := map[string]*mcp.ClientSession{"member": mcpSession(t, srv, env.jwts["member"]), "owner": mcpSession(t, srv, env.jwts["owner"])}
	tool := func(name string, args map[string]any) func(string) string {
		args["workspace_id"] = env.wsID
		return func(who string) string {
			answer, ok := said(t, sessions[who], name, args)
			require.True(t, ok, "%s: %s", name, answer)
			return answer
		}
	}
	resource := func(uri string) func(string) string {
		return func(who string) string {
			res, err := sessions[who].ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
			require.NoError(t, err)
			return res.Contents[0].Text
		}
	}
	for _, r := range []read{
		{"term_search", tool("term_search", map[string]any{"query": "better"}), "handbook", "syndicate", false},
		{"check_vocabulary", tool("check_vocabulary", map[string]any{"profile_id": voice, "text": text}), "better handbook", "better syndicate", false},
		{"brand_vocabulary", resource("brand://profiles/" + env.wsID + "/" + voice + "/vocabulary"), "handbook", "syndicate", false},
		{"brand_terminology", resource("brand://terminology/" + env.wsID), `"forbidden_terms":`, `"forbidden_terms":2`, false},
		{"tm_search", tool("tm_search", map[string]any{"text": "Unpublished", "source_locale": "en", "target_locale": "fr"}), "Non publié", "Inédit", false},
		{"voice check", rest("POST", "/voice-profiles/"+voice+"/check", `{"text":"`+text+`"}`), "better handbook", "better syndicate", false},
		{"draft check", rest("POST", "/context-scans/check-draft", `{"text":"`+text+`","profile":{"name":"Draft"}}`), "better handbook", "better syndicate", false},
		{"profiles", rest("GET", "/profiles", ""), `"forbidden_terms":`, `"forbidden_terms":2`, false},
		{"profile concepts", rest("GET", "/profiles", ""), `"concept_count":`, `"concept_count":4`, false},
		{"block matches", rest("GET", at+"/tm-matches?target_locale=fr", ""), "Non publié", "Inédit", false},
		{"review context", rest("GET", at+"/review-context?target_locale=fr", ""), "Non publié", "Inédit", true},
	} {
		t.Run(r.what, func(t *testing.T) {
			owner, member := r.answer("owner"), r.answer("member")
			assert.Contains(t, member, r.shown)
			assert.NotContains(t, member, r.hidden)
			if r.best {
				return
			}
			assert.Contains(t, owner, r.hidden)
		})
	}

	// Text scored for a project answers to the rules that apply in it.
	for who := range sessions {
		answer, ok := said(t, sessions[who], "suggest_corrections", map[string]any{"project_id": env.pid, "profile_id": voice, "text": text})
		require.True(t, ok, answer)
		assert.Contains(t, answer, "better handbook")
		assert.NotContains(t, answer, "better syndicate", "a rule of another project")
	}
}

// A member who may not view the workspace's content reads none of its voice,
// terms or content memory over MCP.
func TestMCP_WorkspaceReadsTakeViewContent(t *testing.T) {
	env := newThingsEnv(t)
	voice := env.addVoice(t)
	calls := map[string]map[string]any{
		"list_profiles": {}, "get_voice_guide": {"profile_id": voice}, "check_vocabulary": {"profile_id": voice, "text": "Hello"},
		"get_suggested_rules": {"profile_id": voice}, "connector_status": {"connector_id": "shared"},
		"term_search": {"query": "term"}, "tm_search": {"text": "Unpublished", "source_locale": "en", "target_locale": "fr"},
	}
	refused := func(session *mcp.ClientSession) map[string]bool {
		out := map[string]bool{}
		for tool, args := range calls {
			args["workspace_id"] = env.wsID
			_, ok := said(t, session, tool, args)
			out[tool] = !ok
		}
		for _, uri := range []string{"brand://profiles/" + env.wsID + "/" + voice, "brand://terminology/" + env.wsID} {
			_, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
			out[uri] = err != nil
		}
		_, err := session.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "write_in_voice", Arguments: map[string]string{
			"workspace_id": env.wsID, "profile_id": voice, "topic": "a page",
		}})
		out["prompt"] = err != nil
		return out
	}
	for call, no := range refused(mcpSession(t, env.srv, env.jwts["member"])) {
		assert.False(t, no, call)
	}
	require.NoError(t, env.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: env.wsID, SubjectType: platauth.DenySubjectUser, SubjectID: env.userID(t, "member"), DeniedPerms: platauth.PermViewContent,
	}))
	session := mcpSession(t, env.srv, env.jwts["member"])
	for call, no := range refused(session) {
		assert.True(t, no, call)
	}
	assert.Empty(t, listedProjects(t, session))
}
