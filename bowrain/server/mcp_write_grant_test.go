package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	mcpserver "github.com/neokapi/neokapi/bowrain/server/mcp"
	"github.com/neokapi/neokapi/bowrain/service"
)

// The MCP write tools hold the caller to what the HTTP routes hold them to:
// the effective permissions, narrowed by the scopes of the API token a JWT
// was exchanged for. A read-scoped token adds no term, a token whose scopes
// cannot be read signs nothing in, and a full-access token's owner adds a
// term that lands as theirs.
func TestMCPTermAdd_TokenScopesNarrowTheWrite(t *testing.T) {
	s, _ := newTestServer(t)
	cs := withPostgresTerms(t, s)
	ctx := t.Context()
	user, err := s.AuthStore.GetUser(ctx, "test-user")
	require.NoError(t, err)

	ms, err := mcpserver.NewMCPServerWithStore(s.VoiceStore, s.ContentStore, mcpserver.Config{JWTSecret: s.Config.JWTSecret},
		mcpserver.WithTermsResolver(&tbResolverAdapter{s: s}),
		mcpserver.WithMembershipChecker(&mcpMembershipAdapter{auth: s.AuthStore, s: s}),
	)
	require.NoError(t, err)
	hs := httptest.NewServer(ms.Handler())
	t.Cleanup(hs.Close)

	// The workspace's terms are what its projects' logs fold to.
	boundProject(t, cs, "p-grant", "prj_mcpgrantaaaaaaaaaaaaaaaaaaaa")

	connectAs := func(t *testing.T, scopes, text string) (*mcp.ClientSession, error) {
		t.Helper()
		tok, _, err := s.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
			UserID: "test-user", WorkspaceID: "test-ws", Name: text, ScopesJSON: scopes,
		})
		require.NoError(t, err)
		jwt, err := platauth.GenerateExchangedToken(user, tok, s.Config.JWTSecret, time.Hour)
		require.NoError(t, err)
		client := &http.Client{Transport: bearerTransport{header: "Bearer " + jwt}}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "grant", Version: "1"}, nil).
			Connect(ctx, &mcp.StreamableClientTransport{Endpoint: hs.URL, HTTPClient: client}, nil)
		if err == nil {
			t.Cleanup(func() { _ = session.Close() })
		}
		return session, err
	}
	addAs := func(t *testing.T, scopes, text string) bool {
		t.Helper()
		session, err := connectAs(t, scopes, text)
		require.NoError(t, err)
		return callTool(t, session, "term_add", map[string]any{
			"workspace_id": "test-ws",
			"terms":        []map[string]any{{"term": text, "locale": "en"}},
		})
	}
	held := func(t *testing.T, text string) bool {
		t.Helper()
		tb, err := s.wsStores.getTerms(ctx, "test")
		require.NoError(t, err)
		concepts, _, err := tb.Search(ctx, text, "", "", 0, 10)
		require.NoError(t, err)
		for _, c := range concepts {
			if holdsTerm([]termtypes.Concept{c}, text) {
				return true
			}
		}
		return false
	}

	assert.False(t, addAs(t, `["read"]`, "mcpread"), "a read-scoped token adds no term")
	assert.False(t, held(t, "mcpread"))
	_, err = connectAs(t, `not json`, "mcpbroken")
	require.Error(t, err, "a token whose scopes cannot be read signs nothing in")
	assert.False(t, held(t, "mcpbroken"))
	assert.True(t, addAs(t, `["*"]`, "mcpowner"), "the owner's full-access token adds the term")
	assert.True(t, held(t, "mcpowner"), "and it lands in the workspace's terms as the owner's")
}
