package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	"github.com/neokapi/neokapi/bowrain/service"
)

// tokenWorkspaces is a member of two workspaces, A (env.wsID) and B
// (env.otherWS), who holds tokens minted in A.
type tokenWorkspaces struct {
	env       *callerEnv
	user      *platauth.User
	otherSlug string
	bearers   map[string]string
}

func newTokenWorkspaces(t *testing.T) *tokenWorkspaces {
	t.Helper()
	env := newCallerEnv(t)
	srv := env.srv
	ctx := t.Context()
	user, err := srv.AuthStore.GetUserByEmail(ctx, "admin@example.com")
	require.NoError(t, err)
	require.NoError(t, srv.AuthStore.AddMember(ctx, env.otherWS, user.ID, platauth.RoleAdmin))
	other, err := srv.AuthStore.GetWorkspace(ctx, env.otherWS)
	require.NoError(t, err)
	// The person follows languages in a project of each workspace, so each
	// shows in their review inbox.
	fs, ok := store.FollowedLanguages(srv.ContentStore)
	require.True(t, ok)
	require.NoError(t, fs.PutFollowedLanguages(ctx, user.ID, env.pid, []string{"de"}))
	require.NoError(t, fs.PutFollowedLanguages(ctx, user.ID, env.other, []string{"de"}))
	tw := &tokenWorkspaces{env: env, user: user, otherSlug: other.Slug, bearers: map[string]string{}}
	for _, k := range []struct{ name, tool string }{{"personal", ""}, {"tool", "nightly-sync"}} {
		tok, plain, err := srv.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
			UserID: user.ID, WorkspaceID: env.wsID, Name: "bound " + k.name, ScopesJSON: `["*"]`, ToolName: k.tool,
		})
		require.NoError(t, err)
		jwt, err := platauth.GenerateExchangedToken(user, tok, srv.Config.JWTSecret, time.Hour)
		require.NoError(t, err)
		tw.bearers[k.name+" plaintext"] = plain
		tw.bearers[k.name+" jwt"] = jwt
	}
	return tw
}

func (tw *tokenWorkspaces) rest(t *testing.T, bearer, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+bearer)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	tw.env.srv.GetEcho().ServeHTTP(rec, req)
	return rec
}

// An API token works only in the workspace it was minted in, whether sent as
// it is or exchanged for a JWT, and whether personal or a tool's. In another
// workspace its holder belongs to, the workspace and its projects are not
// found, and the listings hold only the token's workspace.
func TestAPIToken_WorksOnlyInItsWorkspace_REST(t *testing.T) {
	tw := newTokenWorkspaces(t)
	env := tw.env
	for name, bearer := range tw.bearers {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, http.StatusOK, tw.rest(t, bearer, http.MethodGet, "/api/v1/"+env.ws+"/projects", "").Code)
			assert.Equal(t, http.StatusOK, tw.rest(t, bearer, http.MethodGet, "/api/v1/"+env.ws+"/"+env.pid, "").Code)

			assert.Equal(t, http.StatusNotFound, tw.rest(t, bearer, http.MethodGet, "/api/v1/"+tw.otherSlug+"/projects", "").Code)
			assert.Equal(t, http.StatusNotFound, tw.rest(t, bearer, http.MethodGet, "/api/v1/"+tw.otherSlug+"/"+env.other, "").Code)
			assert.Equal(t, http.StatusNotFound, tw.rest(t, bearer, http.MethodPost, "/api/v1/"+tw.otherSlug+"/projects",
				`{"name":"Elsewhere","default_source_language":"en"}`).Code)
			assert.Equal(t, http.StatusNotFound, tw.rest(t, bearer, http.MethodGet, "/api/v1/projects/"+env.other+"/sync/main/ref", "").Code)

			rec := tw.rest(t, bearer, http.MethodGet, "/api/v1/workspaces", "")
			require.Equal(t, http.StatusOK, rec.Code)
			var listed []platauth.Workspace
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listed))
			require.Len(t, listed, 1)
			assert.Equal(t, env.wsID, listed[0].ID)

			rec = tw.rest(t, bearer, http.MethodGet, "/api/v1/auth/me/review", "")
			require.Equal(t, http.StatusOK, rec.Code)
			var inbox reviewInboxResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &inbox))
			var inboxProjects []string
			for _, p := range inbox.Projects {
				inboxProjects = append(inboxProjects, p.Project)
			}
			assert.Equal(t, []string{env.pid}, inboxProjects)
		})
	}

	// Signed in without a token, the same person reaches both workspaces.
	jwt, err := platauth.GenerateToken(tw.user, env.srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, tw.rest(t, jwt, http.MethodGet, "/api/v1/"+tw.otherSlug+"/"+env.other, "").Code)
	rec := tw.rest(t, jwt, http.MethodGet, "/api/v1/auth/me/review", "")
	require.Equal(t, http.StatusOK, rec.Code)
	var inbox reviewInboxResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &inbox))
	assert.Len(t, inbox.Projects, 2)
}

// The gRPC service holds a JWT exchanged for an API token to the token's
// workspace, as the REST routes do.
func TestAPIToken_WorksOnlyInItsWorkspace_GRPC(t *testing.T) {
	tw := newTokenWorkspaces(t)
	env := tw.env
	ctx := t.Context()
	for _, name := range []string{"personal jwt", "tool jwt"} {
		t.Run(name, func(t *testing.T) {
			env.jwts[name] = tw.bearers[name]
			_, err := env.grpc.GetProject(env.as(ctx, name), &pb.GetProjectRequest{ProjectId: env.pid})
			require.NoError(t, err)
			_, err = env.grpc.GetProject(env.as(ctx, name), &pb.GetProjectRequest{ProjectId: env.other})
			assert.Equal(t, hidden, grpcOutcome(err))

			resp, err := env.grpc.ListProjects(env.as(ctx, name), &pb.ListProjectsRequest{})
			require.NoError(t, err)
			require.NotEmpty(t, resp.Projects)
			for _, p := range resp.Projects {
				assert.NotEqual(t, env.other, p.Id)
			}
		})
	}
}

// The token an operator mints to act as a workspace's owner works in that
// workspace only, as any other token does.
func TestAPIToken_ImpersonationWorksOnlyInItsWorkspace(t *testing.T) {
	tw := newTokenWorkspaces(t)
	env := tw.env
	ctx := t.Context()
	owner, err := env.srv.AuthStore.GetUserByEmail(ctx, "pm-admin@example.com")
	require.NoError(t, err)
	require.NoError(t, env.srv.AuthStore.AddMember(ctx, env.otherWS, owner.ID, platauth.RoleAdmin))

	e := echo.New()
	e.POST("/impersonate/:id", env.srv.HandleAdminImpersonate)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/impersonate/"+env.wsID, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var minted struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &minted))

	assert.Equal(t, http.StatusOK, tw.rest(t, minted.Token, http.MethodGet, "/api/v1/"+env.ws+"/"+env.pid, "").Code)
	assert.Equal(t, http.StatusNotFound, tw.rest(t, minted.Token, http.MethodGet, "/api/v1/"+tw.otherSlug+"/"+env.other, "").Code)
}

// A private dashboard admits a JWT exchanged for an API token only in the
// workspace the token was minted in.
func TestAPIToken_PrivateDashboardOnlyInItsWorkspace(t *testing.T) {
	tw := newTokenWorkspaces(t)
	env := tw.env
	admits := func(bearer, workspaceID string) bool {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/pulse/x", nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		c := echo.New().NewContext(req, httptest.NewRecorder())
		return pulseAuthCheck(c, env.srv.Config.JWTSecret, env.srv.AuthStore, workspaceID)
	}
	for _, name := range []string{"personal jwt", "tool jwt"} {
		assert.True(t, admits(tw.bearers[name], env.wsID), name)
		assert.False(t, admits(tw.bearers[name], env.otherWS), name)
	}
	jwt, err := platauth.GenerateToken(tw.user, env.srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	assert.True(t, admits(jwt, env.otherWS), "signed in without a token")
}

// mcpAs connects to the server's MCP endpoint with bearer.
func (tw *tokenWorkspaces) mcpAs(t *testing.T, bearer string) *mcp.ClientSession {
	t.Helper()
	return mcpSession(t, tw.env.srv, bearer)
}

// mcpSession connects to srv's MCP endpoint with bearer.
func mcpSession(t *testing.T, srv *Server, bearer string) *mcp.ClientSession {
	t.Helper()
	ms, err := srv.newMCPServer()
	require.NoError(t, err)
	hs := httptest.NewServer(ms.Handler())
	t.Cleanup(hs.Close)
	client := &http.Client{Transport: bearerTransport{header: "Bearer " + bearer}}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "token-workspace", Version: "1"}, nil).
		Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: hs.URL, HTTPClient: client}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// listedProjects is what list_projects answers, by id.
func listedProjects(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_projects", Arguments: map[string]any{}})
	require.NoError(t, err)
	require.False(t, res.IsError)
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out struct {
		Projects []struct {
			ID string `json:"id"`
		} `json:"projects"`
	}
	require.NoError(t, json.Unmarshal(raw, &out))
	ids := make([]string, 0, len(out.Projects))
	for _, p := range out.Projects {
		ids = append(ids, p.ID)
	}
	return ids
}

// The MCP tools hold an API token to its workspace as the REST routes do:
// the other workspace's projects are not listed, not found by id or by name,
// and its workspace tools refuse.
func TestAPIToken_WorksOnlyInItsWorkspace_MCP(t *testing.T) {
	tw := newTokenWorkspaces(t)
	env := tw.env
	other, err := env.srv.ContentStore.GetProject(t.Context(), env.other)
	require.NoError(t, err)
	for name, bearer := range tw.bearers {
		t.Run(name, func(t *testing.T) {
			session := tw.mcpAs(t, bearer)
			assert.ElementsMatch(t, []string{env.pid}, listedProjects(t, session))
			assert.True(t, callTool(t, session, "get_project", map[string]any{"project_id": env.pid}))
			assert.True(t, callTool(t, session, "list_streams", map[string]any{"project_id": env.pid}))

			assert.False(t, callTool(t, session, "get_project", map[string]any{"project_id": env.other}))
			assert.False(t, callTool(t, session, "get_project", map[string]any{"project_id": other.Name}))
			assert.False(t, callTool(t, session, "list_streams", map[string]any{"project_id": env.other}))
			assert.False(t, callTool(t, session, "list_blocks", map[string]any{"project_id": env.other}))
			assert.False(t, callTool(t, session, "term_search", map[string]any{"workspace_id": env.otherWS, "query": "x"}))
		})
	}

	// Signed in without a token, the same person reaches both workspaces.
	jwt, err := platauth.GenerateToken(tw.user, env.srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	session := tw.mcpAs(t, jwt)
	assert.ElementsMatch(t, []string{env.pid, env.other}, listedProjects(t, session))
	assert.True(t, callTool(t, session, "get_project", map[string]any{"project_id": env.other}))
}
