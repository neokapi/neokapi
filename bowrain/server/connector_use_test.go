package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/neokapi/neokapi/bowrain/auth"
	bconn "github.com/neokapi/neokapi/bowrain/connector"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/crypto"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/principal"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	mcpserver "github.com/neokapi/neokapi/bowrain/server/mcp"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// connectorEnv is a callerEnv with connectors: "bound" belongs to the project
// feeds, "shared" to none. The admin may not manage connectors on feeds.
type connectorEnv struct {
	*callerEnv
	conn  *callCountingConnector
	feeds string
}

func newConnectorEnv(t *testing.T) *connectorEnv {
	t.Helper()
	env := &connectorEnv{callerEnv: newCallerEnv(t), conn: &callCountingConnector{}}
	srv, ctx := env.srv, t.Context()
	srv.ConnectorConfigStore = bstore.NewConnectorConfigStore(srv.ContentStore.(*bstore.PostgresStore).DB().DB, connectorTestCipher(t))
	srv.checkConnectorUse()
	env.feeds = mustCreateProject(t, srv, "Feeds", env.wsID).ID
	env.deny(t, "admin", env.feeds)

	srv.ConnectorReg.Register("counting", venueconn.CategoryCMS, func(cfg map[string]string) (platconn.IntegrationConnector, error) {
		return &namedConnector{callCountingConnector: env.conn, id: cfg["id"]}, nil
	})
	for id, cfg := range map[string]map[string]string{"bound": {"id": "bound", "project_id": env.feeds}, "shared": {"id": "shared"}} {
		_, err := srv.Services.Connector.AddConnector(env.wsID, "counting", maps.Clone(cfg))
		require.NoError(t, err)
		_, err = srv.ConnectorConfigStore.Upsert(ctx, &bstore.ConnectorConfig{ID: id, WorkspaceID: env.wsID, Type: "counting", Config: cfg})
		require.NoError(t, err)
	}
	return env
}

// namedConnector is the shared counting connector under its own id. It also
// delivers files, as the forge connector does.
type namedConnector struct {
	*callCountingConnector
	id string
}

func (n *namedConnector) ID() string { return n.id }

func (n *namedConnector) List(context.Context) ([]*platconn.ContentItem, error) {
	n.lists++
	return []*platconn.ContentItem{{ID: "page", Name: "Unpublished page"}}, nil
}

func (n *namedConnector) Status(context.Context) (*venueconn.SyncStatus, error) {
	n.probes++
	return &venueconn.SyncStatus{ConnectorID: n.id, ItemCount: 7}, nil
}

func (n *namedConnector) CheckDelivery(bconn.FileDelivery) error {
	n.checks++
	return nil
}

func (n *namedConnector) DeliverFiles(context.Context, bconn.FileDelivery) (bconn.DeliveryResult, error) {
	return bconn.DeliveryResult{Outcome: bconn.DeliveryOpened, Commit: "abc", PR: &forge.PR{Number: 5, URL: "https://example.com/pr/5"}}, nil
}

func (e *connectorEnv) userID(t *testing.T, who string) string {
	t.Helper()
	claims, err := platauth.ValidateToken(e.jwts[who], e.srv.Config.JWTSecret)
	require.NoError(t, err)
	return claims.Subject
}

// deny withholds manage_connectors from a person on one project.
func (e *connectorEnv) deny(t *testing.T, who, project string) {
	t.Helper()
	require.NoError(t, e.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: e.wsID, ProjectID: project, SubjectType: platauth.DenySubjectUser, SubjectID: e.userID(t, who),
		DeniedPerms: platauth.PermManageConnectors, Reason: "withheld on this project",
	}))
}

// memberCtx carries a member, as the middleware leaves it on a workspace
// route.
func (e *connectorEnv) memberCtx(t *testing.T, who string) context.Context {
	t.Helper()
	p, err := e.srv.resolveCaller(t.Context(), caller{userID: e.userID(t, who)}, e.wsID, "")
	require.NoError(t, err)
	return principal.WithContext(t.Context(), p)
}

func (e *connectorEnv) rest(t *testing.T, who, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/"+e.ws+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.jwts[who])
	rec := httptest.NewRecorder()
	e.srv.GetEcho().ServeHTTP(rec, req)
	dec := json.NewDecoder(rec.Body)
	var answer map[string]any
	if rec.Code == http.StatusNoContent {
		return rec.Code, nil
	}
	require.NoError(t, dec.Decode(&answer))
	require.ErrorIs(t, dec.Decode(&map[string]any{}), io.EOF, "the answer is one document")
	return rec.Code, answer
}

// mcp signs a person in to the MCP server.
func (e *connectorEnv) mcp(t *testing.T, who string) (*mcp.ClientSession, func()) {
	t.Helper()
	ms, err := mcpserver.NewMCPServerWithStore(e.srv.VoiceStore, e.srv.ContentStore, mcpserver.Config{JWTSecret: e.srv.Config.JWTSecret},
		mcpserver.WithConnectorResolver(e.srv.Services.Connector),
		mcpserver.WithMembershipChecker(&mcpMembershipAdapter{auth: e.srv.AuthStore, s: e.srv}))
	require.NoError(t, err)
	hs := httptest.NewServer(ms.Handler())
	session, err := mcp.NewClient(&mcp.Implementation{Name: "use", Version: "1"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: hs.URL, HTTPClient: &http.Client{Transport: bearerTransport{header: "Bearer " + e.jwts[who]}}}, nil)
	require.NoError(t, err)
	return session, func() {
		_ = session.Close()
		hs.Close()
	}
}

// moves runs a fetch and a publish on every surface and returns whether each
// was let through.
func (e *connectorEnv) moves(t *testing.T, who, connector, project string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	body := `{"project_id":"` + project + `"}`
	for _, verb := range []string{"fetch", "publish"} {
		code, answer := e.rest(t, who, http.MethodPost, "/connectors/"+connector+"/"+verb, body)
		require.Contains(t, []int{http.StatusOK, http.StatusForbidden}, code, "%v", answer)
		out["rest "+verb] = code == http.StatusOK
	}

	ctx := e.as(t.Context(), who)
	_, pull := e.grpc.PullContent(ctx, &pb.PullContentRequest{ProjectId: project, ConnectorId: connector})
	_, push := e.grpc.PushContent(ctx, &pb.PushContentRequest{ProjectId: project, ConnectorId: connector})
	for name, err := range map[string]error{"grpc pull": pull, "grpc push": push} {
		require.Contains(t, []codes.Code{codes.OK, codes.PermissionDenied}, status.Code(err), "%v", err)
		out[name] = err == nil
	}

	session, done := e.mcp(t, who)
	defer done()
	for _, tool := range []string{"connector_pull", "connector_push"} {
		out["mcp "+tool] = callTool(t, session, tool, map[string]any{
			"workspace_id": e.wsID, "project_id": project, "connector_id": connector,
		})
	}
	return out
}

func all(through bool) map[string]bool {
	out := map[string]bool{}
	for _, name := range []string{"rest fetch", "rest publish", "grpc pull", "grpc push", "mcp connector_pull", "mcp connector_push"} {
		out[name] = through
	}
	return out
}

// Using a connector that belongs to a project takes the permission on that
// project as well as on the one the request names, on every surface.
func TestConnectorUse_JudgesTheConnectorsOwnProject(t *testing.T) {
	env := newConnectorEnv(t)

	assert.Equal(t, all(false), env.moves(t, "admin", "bound", env.pid), "the connector's project is withheld")
	assert.Zero(t, env.conn.fetches)
	assert.Zero(t, env.conn.publishes)
	blocks, err := env.srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: env.pid})
	require.NoError(t, err)
	assert.Len(t, blocks, 1, "only the seeded block")
	cfg, err := env.srv.ConnectorConfigStore.Get(t.Context(), env.wsID, "bound")
	require.NoError(t, err)
	assert.Empty(t, cfg.LastError, "a refusal is not a failed sync")

	assert.Equal(t, all(false), env.moves(t, "admin", "bound", env.feeds), "naming the withheld project itself")
	assert.Equal(t, all(true), env.moves(t, "admin", "shared", env.pid), "a connector bound to no project")
	assert.Equal(t, all(true), env.moves(t, "owner", "bound", env.feeds), "the connector's own project")
	assert.Equal(t, all(true), env.moves(t, "owner", "bound", env.pid), "both projects are the caller's to manage")
	assert.Equal(t, all(false), env.moves(t, "member", "shared", env.pid), "a member may not use connectors")
	assert.Equal(t, all(false), env.moves(t, "read token", "shared", env.pid), "a token's scopes count")
}

// A config that cannot be read leaves the connector's project unknown, so the
// connector is not used.
func TestConnectorUse_RefusesAConfigItCannotRead(t *testing.T) {
	env := newConnectorEnv(t)
	db := env.srv.ContentStore.(*bstore.PostgresStore).DB().DB
	ctx := principal.WithContext(t.Context(), principal.SystemOf(env.pid))
	fetch := func() error {
		_, err := env.srv.Services.Connector.Fetch(ctx, env.wsID, "sealed", env.pid, platconn.FetchOptions{})
		return err
	}

	// A type with a secret, sealed with another key than the server's.
	_, err := env.srv.ConnectorConfigStore.Upsert(ctx, &bstore.ConnectorConfig{
		ID: "sealed", WorkspaceID: env.wsID, Type: "wordpress", Config: map[string]string{"id": "sealed", "password": "example", "project_id": env.pid},
	})
	require.NoError(t, err)
	_, err = env.srv.Services.Connector.AddConnector(env.wsID, "counting", map[string]string{"id": "sealed"})
	require.NoError(t, err)
	require.NoError(t, fetch(), "a readable config")
	require.Equal(t, 1, env.conn.fetches)

	other, err := crypto.NewCipher(base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210")))
	require.NoError(t, err)
	env.srv.ConnectorConfigStore = bstore.NewConnectorConfigStore(db, other)
	require.Error(t, fetch(), "a config that does not decrypt")
	require.NoError(t, env.srv.connectorRemoval(env.memberCtx(t, "owner"), env.wsID, "sealed"),
		"its project is known, so it can be removed")
	require.ErrorIs(t, env.srv.connectorRemoval(t.Context(), env.wsID, "sealed"), errConnectorProject)

	env.srv.ConnectorConfigStore = bstore.NewConnectorConfigStore(db, connectorTestCipher(t))
	_, err = db.ExecContext(ctx, `UPDATE connector_configs SET config = 'not json' WHERE id = 'sealed'`)
	require.NoError(t, err)
	require.Error(t, fetch(), "a config that does not parse")
	code, _ := env.rest(t, "owner", http.MethodPost, "/connectors/sealed/publish", `{"project_id":"`+env.pid+`"}`)
	assert.Equal(t, http.StatusInternalServerError, code)
	code, _ = env.rest(t, "owner", http.MethodPost, "/connectors/sealed/deliveries", `{}`)
	assert.Equal(t, http.StatusInternalServerError, code)
	code, _ = env.rest(t, "owner", http.MethodDelete, "/connectors/sealed", "")
	assert.Equal(t, http.StatusInternalServerError, code, "its project is unknown")
	assert.Equal(t, 1, env.conn.fetches)
	assert.Zero(t, env.conn.publishes)
}

// Binding a connector or a GitHub repository to a project takes the caller's
// full rights there: a deny rule on the project counts, and nothing is bound.
func TestBindingToAProject_CountsItsDenyRules(t *testing.T) {
	env := newConnectorEnv(t)
	srv, ctx := env.srv, t.Context()

	bind := func(who, project string) int {
		code, _ := env.rest(t, who, http.MethodPost, "/connectors", `{"type":"counting","config":{"id":"new","project_id":"`+project+`"}}`)
		return code
	}
	assert.Equal(t, http.StatusForbidden, bind("admin", env.feeds))
	_, err := srv.ConnectorConfigStore.Get(ctx, env.wsID, "new")
	require.ErrorIs(t, err, bstore.ErrConnectorConfigNotFound)
	assert.Equal(t, http.StatusCreated, bind("admin", env.pid))
	move := func(who, project string) int {
		code, _ := env.rest(t, who, http.MethodPut, "/connectors/new", `{"type":"counting","config":{"project_id":"`+project+`"}}`)
		return code
	}
	assert.Equal(t, http.StatusForbidden, move("admin", env.feeds))
	assert.Equal(t, http.StatusOK, move("owner", env.feeds))

	srv.GitHubApp = setupServerWithApp(t).GitHubApp
	_, err = srv.ForgeInstallationStore.Claim(ctx, 42, env.wsID)
	require.NoError(t, err)
	repository := func(who, project string) int {
		code, _ := env.rest(t, who, http.MethodPost, "/github/installations/42/repositories",
			`{"repository":"acme/site","project_id":"`+project+`"}`)
		return code
	}
	before, err := srv.ConnectorConfigStore.List(ctx, env.wsID)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, repository("admin", env.feeds))
	after, err := srv.ConnectorConfigStore.List(ctx, env.wsID)
	require.NoError(t, err)
	assert.Len(t, after, len(before))
	assert.NotEqual(t, http.StatusForbidden, repository("owner", env.feeds))
}

// Everything else a live connector does is judged on the project it is bound
// to: delivering files, reading a delivery, listing content, the deep status
// probe, and removing it.
func TestConnectorUse_OnItsOwnAccount(t *testing.T) {
	env := newConnectorEnv(t)
	delivery := `{"base":"abc","files":[{"path":"a.txt","content":"aGk="}]}`
	get := func(who, path string) (int, map[string]any) { return env.rest(t, who, http.MethodGet, path, "") }

	code, _ := env.rest(t, "admin", http.MethodPost, "/connectors/bound/deliveries", delivery)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Zero(t, env.conn.checks, "refused before the delivery is looked at")
	code, answer := env.rest(t, "owner", http.MethodPost, "/connectors/bound/deliveries", delivery)
	require.Equal(t, http.StatusAccepted, code, "%v", answer)
	assert.Equal(t, 1, env.conn.checks)
	started := "/connectors/bound/deliveries/" + answer["id"].(string)
	require.Eventually(t, func() bool {
		_, answer = get("owner", started)
		return answer["state"] == bstore.DeliveryDone
	}, 10*time.Second, 20*time.Millisecond)
	code, answer = get("admin", started)
	assert.Equal(t, http.StatusForbidden, code)
	assert.NotContains(t, answer, "pull_request")
	code, _ = env.rest(t, "admin", http.MethodPost, "/connectors/shared/deliveries", delivery)
	assert.Equal(t, http.StatusAccepted, code, "a connector bound to no project")
	env.srv.deliveries.Wait()

	code, _ = get("admin", "/connectors/bound/content")
	assert.Equal(t, http.StatusForbidden, code)
	assert.Zero(t, env.conn.lists)
	code, _ = get("owner", "/connectors/bound/content")
	assert.Equal(t, http.StatusOK, code)
	code, _ = get("viewer", "/connectors/shared/content")
	assert.Equal(t, http.StatusOK, code)

	code, answer = get("admin", "/connectors/bound/status?probe=1")
	assert.Equal(t, http.StatusOK, code)
	assert.Zero(t, env.conn.probes, "the stored state answers instead")
	assert.Empty(t, answer["errors"], "a refusal is no sync error")
	code, _ = get("admin", "/connectors/status?probe=1&ids=bound")
	assert.Equal(t, http.StatusOK, code)
	assert.Zero(t, env.conn.probes)
	_, answer = get("owner", "/connectors/bound/status?probe=1")
	assert.EqualValues(t, 7, answer["item_count"])

	code, _ = env.rest(t, "admin", http.MethodDelete, "/connectors/bound", "")
	assert.Equal(t, http.StatusForbidden, code)
	_, err := env.srv.ConnectorConfigStore.Get(t.Context(), env.wsID, "bound")
	require.NoError(t, err)
	_, err = env.srv.Services.Connector.Connector(env.memberCtx(t, "owner"), env.wsID, "bound")
	require.NoError(t, err, "still live")
	code, _ = env.rest(t, "owner", http.MethodDelete, "/connectors/bound", "")
	assert.Equal(t, http.StatusNoContent, code)
}

// The MCP status tool reads the live connector, so it takes the permission on
// the project a connector belongs to.
func TestConnectorUse_MCPStatus(t *testing.T) {
	env := newConnectorEnv(t)
	status := func(who, connector string) bool {
		session, done := env.mcp(t, who)
		defer done()
		return callTool(t, session, "connector_status", map[string]any{"workspace_id": env.wsID, "connector_id": connector})
	}
	assert.False(t, status("admin", "bound"))
	assert.True(t, status("owner", "bound"))
	assert.True(t, status("viewer", "shared"))
	assert.False(t, status("outsider", "shared"))
}

// Only a member, or the server acting for the connector's own project, uses a
// connector. A context that names nobody is refused.
func TestConnectorUse_RefusesACallerItDoesNotKnow(t *testing.T) {
	env := newConnectorEnv(t)
	svc := env.srv.Services.Connector
	for name, ctx := range map[string]context.Context{
		"nobody":                        t.Context(),
		"a claim token":                 principal.WithContext(t.Context(), principal.ClaimOf(env.feeds)),
		"the server in another project": principal.WithContext(t.Context(), principal.SystemOf(env.pid)),
	} {
		for _, connector := range []string{"bound", "shared"} {
			_, err := svc.Connector(ctx, env.wsID, connector)
			require.ErrorIs(t, err, errConnectorProject, "%s, %s", name, connector)
			_, err = svc.Fetch(ctx, env.wsID, connector, env.feeds, platconn.FetchOptions{})
			require.ErrorIs(t, err, errConnectorProject, "%s, %s", name, connector)
			require.ErrorIs(t, svc.Publish(ctx, env.wsID, connector, env.feeds, platconn.PublishOptions{}), errConnectorProject, "%s, %s", name, connector)
		}
	}
	assert.Zero(t, env.conn.fetches)
	assert.Zero(t, env.conn.publishes)

	server := principal.WithContext(t.Context(), principal.SystemOf(env.feeds))
	_, err := svc.Fetch(server, env.wsID, "bound", env.feeds, platconn.FetchOptions{})
	require.NoError(t, err)
	_, err = svc.Fetch(server, env.wsID, "bound", env.pid, platconn.FetchOptions{})
	require.ErrorIs(t, err, errConnectorProject, "the server moves the bound project's content only")
}

// The server's ingest and its delivery of finished translations use the
// connector on the server's account, with no member behind them.
func TestForge_IngestAndDeliveryRunAsTheServer(t *testing.T) {
	env := newConnectorEnv(t)
	srv, ctx := env.srv, t.Context()
	srv.JobStore, srv.JobQueue = nil, nil // ingest in this process
	proj := &platstore.Project{
		Name: "Repository", WorkspaceID: env.wsID, DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, Properties: map[string]string{"workflow_enabled": "false"},
	}
	require.NoError(t, srv.Services.Project.CreateProject(ctx, proj))
	srv.ConnectorReg.Register("forge", venueconn.CategoryCode, func(cfg map[string]string) (platconn.IntegrationConnector, error) {
		return &namedConnector{callCountingConnector: env.conn, id: cfg["id"]}, nil
	})
	cfg := bstore.ConnectorConfig{ID: "repo", WorkspaceID: env.wsID, Type: "forge", Config: map[string]string{"id": "repo", "project_id": proj.ID}}
	_, err := srv.ConnectorConfigStore.Upsert(ctx, &cfg)
	require.NoError(t, err)
	_, err = srv.Services.Connector.AddConnector(env.wsID, "forge", maps.Clone(cfg.Config))
	require.NoError(t, err)

	srv.forgeIngest(ctx, cfg, forge.PushEvent{}, "test")
	require.Eventually(t, func() bool {
		got, err := srv.ConnectorConfigStore.Get(ctx, env.wsID, "repo")
		return err == nil && (!got.LastSyncAt.IsZero() || got.LastError != "")
	}, 10*time.Second, 20*time.Millisecond)
	got, err := srv.ConnectorConfigStore.Get(ctx, env.wsID, "repo")
	require.NoError(t, err)
	assert.Empty(t, got.LastError)

	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, proj.ID, "main", "en.json",
		[]*model.Block{testBlock("t1", "Hello", map[string]string{"fr": "Bonjour"})}))
	require.NoError(t, srv.deliverToForges(ctx, platev.Event{ProjectID: proj.ID, Data: map[string]string{}}))
	assert.Equal(t, 1, env.conn.publishes)
}

// A database that cannot answer is a 503 on every permission read, and files
// no denial: nothing was learned about the caller.
func TestPermissionsThatCannotBeRead_AnswerUnavailable(t *testing.T) {
	env := newConnectorEnv(t)
	srv := env.srv
	var denials atomic.Int32
	srv.EventBus.Subscribe(platev.EventAuthzDenied, func(platev.Event) { denials.Add(1) })
	code := func(who, method, path, body string) int {
		c, _ := env.rest(t, who, method, path, body)
		return c
	}
	fetch := `{"project_id":"` + env.pid + `"}`
	require.Equal(t, http.StatusForbidden, code("viewer", http.MethodPost, "/connectors/shared/fetch", fetch))
	require.Eventually(t, func() bool { return denials.Load() > 0 }, 5*time.Second, 10*time.Millisecond, "a refusal is recorded")
	denials.Store(0)

	whole := srv.AuthStore
	for name, store := range map[string]auth.AuthStore{
		"grants":     unreadableGrants{AuthStore: whole},
		"deny rules": unreadableDenies{whole},
	} {
		srv.AuthStore = store
		assert.Equal(t, http.StatusServiceUnavailable, code("owner", http.MethodGet, "/"+env.pid, ""), name)
		assert.Equal(t, http.StatusServiceUnavailable, code("owner", http.MethodPost, "/connectors/shared/fetch", fetch), name)
	}
	// The route's own read succeeds and the one on the connector's project
	// fails.
	srv.AuthStore = unreadableGrants{AuthStore: whole, only: env.feeds}
	assert.Equal(t, http.StatusServiceUnavailable, code("owner", http.MethodPost, "/connectors/bound/fetch", fetch))
	assert.Equal(t, http.StatusServiceUnavailable, code("owner", http.MethodPost, "/connectors/shared/fetch", `{"project_id":"`+env.feeds+`"}`))
	_, err := env.grpc.PullContent(env.as(t.Context(), "owner"), &pb.PullContentRequest{ProjectId: env.pid, ConnectorId: "bound"})
	assert.Equal(t, codes.Unavailable, status.Code(err))
	// A client that went away: the reads fail on its cancelled context.
	srv.AuthStore = unreadableGrants{AuthStore: whole}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	c := echo.New().NewContext(httptest.NewRequestWithContext(gone, http.MethodGet, "/", nil), httptest.NewRecorder())
	c.Set("user_id", env.userID(t, "owner"))
	c.Set("workspace_id", env.wsID)
	c.Set("workspace_role", platauth.RoleOwner)
	require.NoError(t, srv.ProjectAccessMiddleware()(func(*echo.Context) error {
		t.Error("the route ran with no permissions resolved")
		return nil
	})(c))

	srv.AuthStore = whole
	cfg, err := srv.ConnectorConfigStore.Get(t.Context(), env.wsID, "bound")
	require.NoError(t, err)
	assert.Empty(t, cfg.LastError)
	assert.Zero(t, env.conn.fetches)

	// The refusal after the faults is the only denial.
	require.Equal(t, http.StatusForbidden, code("viewer", http.MethodPost, "/connectors/shared/fetch", fetch))
	require.Eventually(t, func() bool { return denials.Load() > 0 }, 5*time.Second, 10*time.Millisecond)
	assert.EqualValues(t, 1, denials.Load())
}

// unreadableDenies is an auth store that cannot read deny rules.
type unreadableDenies struct{ auth.AuthStore }

func (unreadableDenies) ResolveDenies(context.Context, string, string, string, platauth.Role) (platauth.Permission, error) {
	return 0, errors.New("connection reset by peer")
}
