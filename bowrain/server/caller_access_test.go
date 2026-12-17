package server

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
)

// Every method of the gRPC service declares what it asks of its caller, and
// every declaration names a method. A new one fails here until it does.
func TestEveryGRPCMethodDeclaresItsAccess(t *testing.T) {
	var methods []string
	for _, m := range pb.NeokapiService_ServiceDesc.Methods {
		methods = append(methods, m.MethodName)
	}
	for _, m := range pb.NeokapiService_ServiceDesc.Streams {
		methods = append(methods, m.StreamName)
	}
	assert.ElementsMatch(t, methods, slices.Collect(maps.Keys(grpcMethods)))
}

// callerEnv is a server with one project and people of every kind beside it.
type callerEnv struct {
	srv            *Server
	ws, wsID, pid  string
	mcpURL         string
	grpc           pb.NeokapiServiceClient
	jwts           map[string]string
	otherWS, other string
	revoke         func()
}

func newCallerEnv(t *testing.T) *callerEnv {
	t.Helper()
	srv, ownerJWT, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()
	env := &callerEnv{srv: srv, ws: wsSlug, wsID: wsID, pid: pid, jwts: map[string]string{"owner": ownerJWT}}

	person := func(name string, role platauth.Role) *platauth.User {
		u := &platauth.User{Email: name + "@example.com", Name: name}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
		if role != "" {
			require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, role))
		}
		jwt, err := platauth.GenerateToken(u, srv.Config.JWTSecret, time.Hour)
		require.NoError(t, err)
		env.jwts[name] = jwt
		return u
	}
	grant := func(u *platauth.User, role string, extra map[string]any) {
		payload := map[string]any{"user_id": u.ID, "role_id": roleIDNamed(t, srv, wsID, role)}
		maps.Copy(payload, extra)
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/"+pid+"/members", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+ownerJWT)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}
	token := func(name string, u *platauth.User, scopes, tool string) string {
		tok, _, err := srv.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
			UserID: u.ID, WorkspaceID: wsID, Name: name, ScopesJSON: scopes, ToolName: tool,
		})
		require.NoError(t, err)
		jwt, err := platauth.GenerateExchangedToken(u, tok, srv.Config.JWTSecret, time.Hour)
		require.NoError(t, err)
		env.jwts[name] = jwt
		return tok.ID
	}

	person("viewer", platauth.RoleViewer)
	person("member", platauth.RoleMember)
	admin := person("admin", platauth.RoleAdmin)
	developer := person("developer", platauth.RoleMember)
	grant(developer, "developer", nil)
	german := person("german", platauth.RoleMember)
	grant(german, "project-admin", map[string]any{"languages": []string{"de"}})
	outsider := person("outsider", "")
	token("read token", admin, `["read"]`, "")
	token("tool token", admin, `["*"]`, "nightly-sync")
	revoked := token("revoked token", admin, `["*"]`, "")
	env.revoke = func() { require.NoError(t, srv.AuthStore.DeleteAPIToken(ctx, revoked)) }

	// A paid plan, so no project cap meets the creation calls.
	setPlan(t, srv, wsID, billing.PlanPro)

	// The outsider belongs to a workspace of their own.
	ws := &platauth.Workspace{Name: "Other", Slug: "other-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, ws))
	require.NoError(t, srv.AuthStore.AddMember(ctx, ws.ID, outsider.ID, platauth.RoleOwner))
	env.otherWS = ws.ID
	env.other = mustCreateProject(t, srv, "Theirs", ws.ID).ID

	cs, ok := srv.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	vs, err := bvoice.NewPostgresVoiceStore(cs.DB())
	require.NoError(t, err)
	srv.VoiceStore = vs
	seedBlocks(t, srv, pid, testBlock("b1", "Hello", nil))
	ms, err := srv.newMCPServer()
	require.NoError(t, err)
	hs := httptest.NewServer(ms.Handler())
	t.Cleanup(hs.Close)
	env.mcpURL = hs.URL

	lis := bufconn.Listen(bufSize)
	gs := grpc.NewServer(
		grpc.UnaryInterceptor(GRPCAuthUnaryInterceptor(srv.Config.JWTSecret, srv.AuthStore)),
		grpc.StreamInterceptor(GRPCAuthStreamInterceptor(srv.Config.JWTSecret, srv.AuthStore)),
	)
	pb.RegisterNeokapiServiceServer(gs, NewGRPCServer(srv))
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	conn, err := grpc.NewClient("passthrough://bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	env.grpc = pb.NewNeokapiServiceClient(conn)
	return env
}

func (e *callerEnv) connect(t *testing.T, who string) (*mcp.ClientSession, error) {
	t.Helper()
	client := &http.Client{Transport: bearerTransport{header: "Bearer " + e.jwts[who]}}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "access", Version: "1"}, nil).
		Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: e.mcpURL, HTTPClient: client}, nil)
	if err == nil {
		t.Cleanup(func() { _ = session.Close() })
	}
	return session, err
}

func (e *callerEnv) as(ctx context.Context, who string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+e.jwts[who])
}

// What a call came to. A connector that does not exist answers after the
// access check, so its error is permitted too.
const (
	permitted = "permitted"
	refused   = "refused"
	hidden    = "not found"
)

func mcpOutcome(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any) string {
	t.Helper()
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	require.NoError(t, err)
	if !res.IsError {
		return permitted
	}
	text, _ := res.Content[0].(*mcp.TextContent)
	require.NotNil(t, text)
	switch {
	case strings.Contains(text.Text, "not permitted"):
		return refused
	case strings.Contains(text.Text, "project not found"), strings.Contains(text.Text, "not authorized for workspace"):
		return hidden
	case strings.Contains(text.Text, "connector") && strings.Contains(text.Text, "none"):
		return permitted
	}
	return text.Text
}

// The MCP tools hold a caller to what the REST routes hold them to.
func TestMCPTools_HoldCallersToTheirPermissions(t *testing.T) {
	env := newCallerEnv(t)
	project := map[string]any{"project_id": env.pid}
	with := func(base map[string]any, extra map[string]any) map[string]any {
		out := maps.Clone(base)
		maps.Copy(out, extra)
		return out
	}
	connector := with(project, map[string]any{"workspace_id": env.wsID, "connector_id": "none"})
	calls := map[string]struct {
		tool string
		args map[string]any
	}{
		"read":        {"get_project", project},
		"version":     {"create_version", with(project, map[string]any{"label": "v1"})},
		"settings":    {"update_project", with(project, map[string]any{"name": "Members Test"})},
		"pull":        {"connector_pull", connector},
		"push":        {"connector_push", connector},
		"flow fr":     {"run_flow", with(project, map[string]any{"flow_name": "pseudo-translate", "target_locale": "fr"})},
		"flow de":     {"run_flow", with(project, map[string]any{"flow_name": "pseudo-translate", "target_locale": "de"})},
		"new project": {"create_project", map[string]any{"workspace_id": env.wsID, "name": "New", "source_language": "en", "target_languages": []string{"fr"}}},
		"import":      {"tm_import", map[string]any{"workspace_id": env.wsID, "source_locale": "en", "target_locale": "fr", "entries": []map[string]any{{"source": "Hello", "target": "Bonjour"}}}},
		"list voices": {"list_profiles", map[string]any{"workspace_id": env.wsID}},
		"find a term": {"term_search", map[string]any{"workspace_id": env.wsID, "query": "x"}},
	}
	all := slices.Collect(maps.Keys(calls))
	for who, may := range map[string][]string{
		"viewer":     {"read", "list voices", "find a term"},
		"member":     {"read", "flow fr", "flow de", "new project", "list voices", "find a term"},
		"admin":      all,
		"tool token": all,
		"read token": {"read", "list voices", "find a term"},
		// The grant holds manage_connectors on the project; the connector
		// belongs to the workspace, where a member does not hold it.
		"developer": {"read", "version", "flow fr", "flow de", "new project", "list voices", "find a term"},
		"german":    {"read", "version", "settings", "flow de", "new project", "list voices", "find a term"},
	} {
		t.Run(who, func(t *testing.T) {
			session, err := env.connect(t, who)
			require.NoError(t, err)
			for name, c := range calls {
				want := refused
				if slices.Contains(may, name) {
					want = permitted
				}
				assert.Equal(t, want, mcpOutcome(t, session, c.tool, c.args), name)
			}
		})
	}
	t.Run("outsider", func(t *testing.T) {
		session, err := env.connect(t, "outsider")
		require.NoError(t, err)
		for name, c := range calls {
			assert.Equal(t, hidden, mcpOutcome(t, session, c.tool, c.args), name)
		}
	})
	t.Run("a revoked token signs nothing in", func(t *testing.T) {
		session, err := env.connect(t, "revoked token")
		require.NoError(t, err)
		require.Equal(t, permitted, mcpOutcome(t, session, "get_project", project))
		require.NoError(t, session.Close())
		env.revoke()
		_, err = env.connect(t, "revoked token")
		require.Error(t, err)
	})
}

// A project created over MCP belongs to its creator, as one created over the
// REST route does, and counts against the Free plan's cap on both surfaces.
func TestCreateProject_OffTheRESTRoutes(t *testing.T) {
	env := newCallerEnv(t)
	session, err := env.connect(t, "member")
	require.NoError(t, err)
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "create_project", Arguments: map[string]any{
		"workspace_id": env.wsID, "name": "Agent project", "source_language": "en", "target_languages": []string{"fr"},
	}})
	require.NoError(t, err)
	require.False(t, res.IsError, "%+v", res.Content)

	projects, err := env.srv.ContentStore.ListProjects(t.Context())
	require.NoError(t, err)
	i := slices.IndexFunc(projects, func(p *store.Project) bool { return p.Name == "Agent project" })
	require.GreaterOrEqual(t, i, 0)
	members, err := env.srv.AuthStore.ListProjectMembers(t.Context(), projects[i].ID)
	require.NoError(t, err)
	require.Len(t, members, 1)

	setPlan(t, env.srv, env.wsID, billing.PlanFree)
	limit := billing.ProjectAbuseCap(billing.PlanFree)
	for held := 2; held < limit; held++ {
		mustCreateProject(t, env.srv, "Filler", env.wsID)
	}
	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "create_project", Arguments: map[string]any{
		"workspace_id": env.wsID, "name": "One more", "source_language": "en", "target_languages": []string{"fr"},
	}})
	require.NoError(t, err)
	require.True(t, res.IsError)
	_, err = env.grpc.CreateProject(env.as(t.Context(), "member"), &pb.CreateProjectRequest{Name: "One more", SourceLocale: "en", WorkspaceId: env.wsID})
	require.Equal(t, codes.ResourceExhausted, status.Code(err), "%v", err)
}

func grpcOutcome(err error) string {
	switch status.Code(err) {
	case codes.PermissionDenied:
		return refused
	case codes.NotFound:
		return hidden
	}
	return permitted
}

// The gRPC methods hold a caller to what the REST routes hold them to.
func TestGRPCMethods_HoldCallersToTheirPermissions(t *testing.T) {
	env := newCallerEnv(t)
	calls := map[string]func(ctx context.Context) error{
		"read": func(ctx context.Context) error {
			_, err := env.grpc.GetProject(ctx, &pb.GetProjectRequest{ProjectId: env.pid})
			return err
		},
		"versions": func(ctx context.Context) error {
			_, err := env.grpc.ListVersions(ctx, &pb.ListVersionsRequest{ProjectId: env.pid})
			return err
		},
		"version": func(ctx context.Context) error {
			_, err := env.grpc.CreateVersion(ctx, &pb.CreateVersionRequest{ProjectId: env.pid, Label: "v1"})
			return err
		},
		"pull": func(ctx context.Context) error {
			_, err := env.grpc.PullContent(ctx, &pb.PullContentRequest{ProjectId: env.pid, ConnectorId: "none"})
			return err
		},
		"push": func(ctx context.Context) error {
			_, err := env.grpc.PushContent(ctx, &pb.PushContentRequest{ProjectId: env.pid, ConnectorId: "none"})
			return err
		},
		"flow": func(ctx context.Context) error {
			stream, err := env.grpc.ExecuteFlow(ctx, &pb.ExecuteFlowRequest{ProjectId: env.pid, FlowConfig: "name: t\ntools:\n  - case-transform"})
			if err != nil {
				return err
			}
			for err == nil {
				_, err = stream.Recv()
			}
			return err
		},
		"new project": func(ctx context.Context) error {
			_, err := env.grpc.CreateProject(ctx, &pb.CreateProjectRequest{Name: "New", SourceLocale: "en", WorkspaceId: env.wsID})
			return err
		},
	}
	all := slices.Collect(maps.Keys(calls))
	for who, may := range map[string][]string{
		"viewer":     {"read", "versions"},
		"member":     {"read", "versions", "flow", "new project"},
		"developer":  {"read", "versions", "version", "flow", "new project"},
		"admin":      all,
		"tool token": all,
		"read token": {"read", "versions"},
	} {
		t.Run(who, func(t *testing.T) {
			for name, call := range calls {
				want := refused
				if slices.Contains(may, name) {
					want = permitted
				}
				err := call(env.as(t.Context(), who))
				got := grpcOutcome(err)
				if want == permitted && got == hidden && (name == "pull" || name == "push") {
					// The connector, which does not exist, answers.
					assert.NotContains(t, status.Convert(err).Message(), "project not found")
					got = permitted
				}
				assert.Equal(t, want, got, "%s: %v", name, err)
			}
		})
	}
	t.Run("outsider", func(t *testing.T) {
		for name, call := range calls {
			assert.Equal(t, hidden, grpcOutcome(call(env.as(t.Context(), "outsider"))), name)
		}
	})
	t.Run("a project names its workspace", func(t *testing.T) {
		_, err := env.grpc.CreateProject(env.as(t.Context(), "admin"), &pb.CreateProjectRequest{Name: "New"})
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})
	t.Run("a revoked token signs nothing in", func(t *testing.T) {
		read := calls["read"]
		require.NoError(t, read(env.as(t.Context(), "revoked token")))
		env.revoke()
		assert.Equal(t, codes.Unauthenticated, status.Code(read(env.as(t.Context(), "revoked token"))))
	})
}

// A subscription delivers the events of the projects its caller may view,
// without the data an event carries for the server's own use.
func TestGRPCSubscribe_DeliversOnlyWhatTheCallerMayView(t *testing.T) {
	env := newCallerEnv(t)
	ctx, cancel := context.WithTimeout(env.as(t.Context(), "viewer"), 20*time.Second)
	defer cancel()
	stream, err := env.grpc.Subscribe(ctx, &pb.SubscribeRequest{EventTypes: []string{string(platev.EventBlockUpdated)}})
	require.NoError(t, err)
	got := make(chan *pb.EventResponse, 8)
	go func() {
		defer close(got)
		for {
			ev, err := stream.Recv()
			if err != nil {
				return
			}
			got <- ev
		}
	}()

	publish := func(project, item string) {
		env.srv.EventBus.Publish(platev.Event{
			Type: platev.EventBlockUpdated, Source: "test", ProjectID: project,
			Data: map[string]string{"item_name": item, "internal_note": "kept here"},
		})
	}
	// The subscription is registered after the stream opens, so publish until
	// one of the caller's own events arrives. The other workspace's event goes
	// first each time.
	var first *pb.EventResponse
	require.Eventually(t, func() bool {
		publish(env.other, "theirs")
		publish(env.pid, "ours")
		select {
		case first = <-got:
			return first != nil
		case <-time.After(50 * time.Millisecond):
			return false
		}
	}, 10*time.Second, 20*time.Millisecond)

	publish(env.other, "theirs")
	publish(env.pid, "last")
	assert.Equal(t, "ours", first.Metadata["item_name"])
	assert.NotContains(t, first.Metadata, "internal_note")
	for ev := range got {
		require.Equal(t, env.pid, ev.ProjectId, "an event of another workspace was delivered")
		if ev.Metadata["item_name"] == "last" {
			return
		}
	}
	t.Fatal("the stream ended before the last event")
}
