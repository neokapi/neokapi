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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/principal"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	"github.com/neokapi/neokapi/bowrain/service"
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

	seedBlocks(t, srv, pid, testBlock("b1", "Hello", nil))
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

func (e *callerEnv) as(ctx context.Context, who string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+e.jwts[who])
}

// What a call came to.
const (
	permitted = "permitted"
	refused   = "refused"
	hidden    = "not found"
)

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

// A project created over gRPC belongs to its creator, as one created over the
// REST route does, and counts against the Free plan's cap.
func TestGRPCCreateProject_GivesWhatTheRouteGives(t *testing.T) {
	env := newCallerEnv(t)
	ctx := env.as(t.Context(), "member")
	req := &pb.CreateProjectRequest{Name: "New", SourceLocale: "en", TargetLocales: []string{"fr"}, WorkspaceId: env.wsID}
	p, err := env.grpc.CreateProject(ctx, req)
	require.NoError(t, err)
	members, err := env.srv.AuthStore.ListProjectMembers(t.Context(), p.Id)
	require.NoError(t, err)
	require.Len(t, members, 1)

	setPlan(t, env.srv, env.wsID, billing.PlanFree)
	for held := 2; held < billing.ProjectAbuseCap(billing.PlanFree); held++ {
		mustCreateProject(t, env.srv, "Filler", env.wsID)
	}
	_, err = env.grpc.CreateProject(ctx, req)
	require.Equal(t, codes.ResourceExhausted, status.Code(err), "%v", err)
}

// A stream ends when the token it was opened with expires.
func TestGRPCSubscribe_EndsWhenTheTokenExpires(t *testing.T) {
	env := newCallerEnv(t)
	u := &platauth.User{Email: "brief@example.com", Name: "brief"}
	require.NoError(t, env.srv.AuthStore.CreateUser(t.Context(), u))
	require.NoError(t, env.srv.AuthStore.AddMember(t.Context(), env.wsID, u.ID, platauth.RoleMember))
	jwt, err := platauth.GenerateToken(u, env.srv.Config.JWTSecret, 2*time.Second)
	require.NoError(t, err)
	env.jwts["brief"] = jwt

	ctx, cancel := context.WithTimeout(env.as(t.Context(), "brief"), 20*time.Second)
	defer cancel()
	stream, err := env.grpc.Subscribe(ctx, &pb.SubscribeRequest{})
	require.NoError(t, err)
	for err == nil {
		_, err = stream.Recv()
	}
	assert.Equal(t, codes.Unauthenticated, status.Code(err), "%v", err)
}

// A membership that carries no role and no grant is no membership, for a call
// that asks for nothing more as well.
func TestResolveCaller_RefusesAMembershipWithNoRole(t *testing.T) {
	env := newCallerEnv(t)
	env.srv.AuthStore = roleless{env.srv.AuthStore}
	who := caller{userID: "someone", path: "test"}
	_, err := env.srv.authorizeCaller(t.Context(), who, env.wsID, env.pid, principal.Need{})
	require.ErrorIs(t, err, principal.ErrNoMember)
}

type roleless struct{ auth.AuthStore }

func (roleless) GetMembership(_ context.Context, workspaceID, userID string) (*platauth.Membership, error) {
	return &platauth.Membership{WorkspaceID: workspaceID, UserID: userID}, nil
}
