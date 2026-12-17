package server

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/crypto"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	mcpserver "github.com/neokapi/neokapi/bowrain/server/mcp"
	bstore "github.com/neokapi/neokapi/bowrain/store"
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

// namedConnector is the shared counting connector under its own id.
type namedConnector struct {
	*callCountingConnector
	id string
}

func (n *namedConnector) ID() string { return n.id }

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

func (e *connectorEnv) rest(t *testing.T, who, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/"+e.ws+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.jwts[who])
	rec := httptest.NewRecorder()
	e.srv.GetEcho().ServeHTTP(rec, req)
	dec := json.NewDecoder(rec.Body)
	var answer map[string]any
	require.NoError(t, dec.Decode(&answer))
	require.ErrorIs(t, dec.Decode(&map[string]any{}), io.EOF, "the answer is one document")
	return rec.Code, answer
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

	ms, err := mcpserver.NewMCPServerWithStore(e.srv.VoiceStore, e.srv.ContentStore, mcpserver.Config{JWTSecret: e.srv.Config.JWTSecret},
		mcpserver.WithConnectorResolver(e.srv.Services.Connector),
		mcpserver.WithMembershipChecker(&mcpMembershipAdapter{auth: e.srv.AuthStore, s: e.srv}))
	require.NoError(t, err)
	hs := httptest.NewServer(ms.Handler())
	defer hs.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "use", Version: "1"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: hs.URL, HTTPClient: &http.Client{Transport: bearerTransport{header: "Bearer " + e.jwts[who]}}}, nil)
	require.NoError(t, err)
	defer func() { _ = session.Close() }()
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
	ctx := t.Context()
	fetch := func() error {
		_, err := env.srv.Services.Connector.Fetch(ctx, env.wsID, "sealed", env.pid, platconn.FetchOptions{})
		return err
	}

	// A type with a secret, sealed with another key than the server's.
	_, err := env.srv.ConnectorConfigStore.Upsert(ctx, &bstore.ConnectorConfig{
		ID: "sealed", WorkspaceID: env.wsID, Type: "wordpress", Config: map[string]string{"id": "sealed", "password": "example"},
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

	env.srv.ConnectorConfigStore = bstore.NewConnectorConfigStore(db, connectorTestCipher(t))
	_, err = db.ExecContext(ctx, `UPDATE connector_configs SET config = 'not json' WHERE id = 'sealed'`)
	require.NoError(t, err)
	require.Error(t, fetch(), "a config that does not parse")
	code, _ := env.rest(t, "owner", http.MethodPost, "/connectors/sealed/publish", `{"project_id":"`+env.pid+`"}`)
	assert.Equal(t, http.StatusInternalServerError, code)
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
