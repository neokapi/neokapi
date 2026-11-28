package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleTokenExchange_WithAPIToken(t *testing.T) {
	srv, _, wsSlug := newTokenTestServer(t)
	e := srv.GetEcho()

	// Create an API token via the API using a JWT.
	jwtToken, _ := platauth.GenerateToken(
		&platauth.User{ID: "ignored"}, // we need the real user
		srv.Config.JWTSecret, 1*time.Hour)
	// Instead, get JWT from newTokenTestServer and create API token.
	_ = jwtToken

	// Re-setup: create user, workspace, API token directly.
	ctx := t.Context()
	user := &platauth.User{Email: "exchange@example.com", Name: "Exchange User"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, user))

	ws := &platauth.Workspace{Name: "Exchange WS", Slug: "exchange-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, ws))
	require.NoError(t, srv.AuthStore.AddMember(ctx, ws.ID, user.ID, platauth.RoleOwner))

	plaintext := "bwt_exchange123456789abcdef0123456789abcdef0123456789abcdef01234567"
	hash := sha256.Sum256([]byte(plaintext))
	tokenHash := hex.EncodeToString(hash[:])

	apiToken := &platauth.APIToken{
		UserID:      user.ID,
		WorkspaceID: ws.ID,
		Name:        "Exchange Token",
		TokenPrefix: plaintext[:8],
		Scopes:      `["*"]`,
	}
	require.NoError(t, srv.AuthStore.CreateAPIToken(ctx, apiToken, tokenHash))
	_ = wsSlug

	// Exchange the API token for a JWT.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token/exchange", nil)
	req.Header.Set("Authorization", "Bearer "+plaintext)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp TokenExchangeResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.AccessToken)
	assert.Equal(t, "Bearer", resp.TokenType)
	assert.Equal(t, 3600, resp.ExpiresIn)

	// Validate the returned JWT contains the correct claims.
	claims, err := platauth.ValidateToken(resp.AccessToken, srv.Config.JWTSecret)
	require.NoError(t, err)
	assert.Equal(t, user.ID, claims.Subject)
	assert.Equal(t, "exchange@example.com", claims.Email)
	assert.Equal(t, "Exchange User", claims.Name)

	// Verify the JWT expires in ~1 hour.
	expiresAt := claims.ExpiresAt.Time
	assert.WithinDuration(t, time.Now().Add(1*time.Hour), expiresAt, 5*time.Second)
}

func TestHandleTokenExchange_WithJWT(t *testing.T) {
	// A regular JWT should also work (the middleware accepts both).
	srv, jwt, _ := newTokenTestServer(t)
	e := srv.GetEcho()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token/exchange", nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp TokenExchangeResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.AccessToken)
	assert.Equal(t, "Bearer", resp.TokenType)
}

func TestHandleTokenExchange_Unauthorized(t *testing.T) {
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-exchange-secret"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)
	e := srv.GetEcho()

	// No auth header at all.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token/exchange", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleTokenExchange_InvalidAPIToken(t *testing.T) {
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-exchange-secret"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)
	e := srv.GetEcho()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token/exchange", nil)
	req.Header.Set("Authorization", "Bearer bwt_invalid_token_that_does_not_exist")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleTokenExchange_ReturnedJWTWorksForAuth(t *testing.T) {
	srv, _, _ := newTokenTestServer(t)
	e := srv.GetEcho()

	ctx := t.Context()
	user := &platauth.User{Email: "roundtrip@example.com", Name: "Roundtrip User"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, user))

	// Create API token.
	plaintext := "bwt_roundtrip23456789abcdef0123456789abcdef0123456789abcdef01234567"
	hash := sha256.Sum256([]byte(plaintext))
	tokenHash := hex.EncodeToString(hash[:])

	ws := &platauth.Workspace{Name: "RT WS", Slug: "rt-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, ws))
	require.NoError(t, srv.AuthStore.AddMember(ctx, ws.ID, user.ID, platauth.RoleOwner))

	apiToken := &platauth.APIToken{
		UserID:      user.ID,
		WorkspaceID: ws.ID,
		Name:        "Roundtrip Token",
		TokenPrefix: plaintext[:8],
		Scopes:      `["*"]`,
	}
	require.NoError(t, srv.AuthStore.CreateAPIToken(ctx, apiToken, tokenHash))

	// Step 1: Exchange API token for JWT.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token/exchange", nil)
	req.Header.Set("Authorization", "Bearer "+plaintext)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp TokenExchangeResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	// Step 2: Use the returned JWT to call /auth/me.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req2.Header.Set("Authorization", "Bearer "+resp.AccessToken)
	rec2 := httptest.NewRecorder()
	e.ServeHTTP(rec2, req2)

	require.Equal(t, http.StatusOK, rec2.Code)
	var meResp map[string]any
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &meResp))
	assert.Equal(t, "roundtrip@example.com", meResp["email"])
	assert.Equal(t, "Roundtrip User", meResp["name"])
}

// A JWT exchanged for an API token is that token's request: the middleware
// records the same token, scopes and tool for it as for the token itself, so a
// push it commits carries no approval and its scopes still narrow it. A JWT
// exchanged again keeps the token.
func TestHandleTokenExchange_TheJWTActsAsTheToken(t *testing.T) {
	srv, _, _ := newTokenTestServer(t)
	e := srv.GetEcho()
	ctx := t.Context()

	user := &platauth.User{Email: "tool-issuer@example.com", Name: "Tool Issuer"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, user))
	ws := &platauth.Workspace{Name: "Tool WS", Slug: "tool-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, ws))
	require.NoError(t, srv.AuthStore.AddMember(ctx, ws.ID, user.ID, platauth.RoleOwner))

	exchange := func(t *testing.T, bearer string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token/exchange", nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp TokenExchangeResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp.AccessToken
	}

	type seen struct{ id, scopes, tool, author string }
	observe := func(t *testing.T, bearer string) seen {
		t.Helper()
		var got seen
		h := AuthMiddleware(srv.Config.JWTSecret, srv.AuthStore)(func(c *echo.Context) error {
			got.id, _ = c.Get("api_token_id").(string)
			got.scopes, _ = c.Get("api_token_scopes").(string)
			got.tool, _ = c.Get(toolNameKey).(string)
			got.author, _ = c.Get("author_identity").(string)
			return c.NoContent(http.StatusNoContent)
		})
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		require.NoError(t, h(e.NewContext(req, rec)))
		require.Equal(t, http.StatusNoContent, rec.Code)
		return got
	}

	for _, tc := range []struct {
		name, plaintext, tool, scopes string
	}{
		{"a tool's scoped token", "bwt_toolexch3456789abcdef0123456789abcdef0123456789abcdef01234567", "ci-sync", `["sync:write"]`},
		{"a personal full-access token", "bwt_personal456789abcdef0123456789abcdef0123456789abcdef01234567", "", `["*"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hash := sha256.Sum256([]byte(tc.plaintext))
			tok := &platauth.APIToken{
				UserID: user.ID, WorkspaceID: ws.ID, Name: tc.name,
				TokenPrefix: tc.plaintext[:8], Scopes: tc.scopes, ToolName: tc.tool,
			}
			if tc.tool != "" {
				tok.IssuedBy = user.ID
			}
			require.NoError(t, srv.AuthStore.CreateAPIToken(ctx, tok, hex.EncodeToString(hash[:])))

			direct := observe(t, tc.plaintext)
			require.Equal(t, tok.ID, direct.id)
			assert.Equal(t, tc.scopes, direct.scopes)
			assert.Equal(t, tc.tool, direct.tool)

			once := exchange(t, tc.plaintext)
			assert.Equal(t, direct, observe(t, once), "an exchanged JWT")
			assert.Equal(t, direct, observe(t, exchange(t, once)), "a JWT exchanged again")
		})
	}

	// A session JWT that no token was exchanged for stays the member's.
	plain, err := platauth.GenerateToken(user, srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	assert.Equal(t, seen{}, observe(t, plain))
	assert.Equal(t, seen{}, observe(t, exchange(t, plain)))
}
