package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/model"
)

// A token's scopes are its restriction, so scopes the server cannot read
// restrict it to nothing: the token is refused on every route, write and
// read, flat and workspace-scoped, and through the JWT it was exchanged for.
// The token routes never store such scopes; a row written another way still
// grants nothing.
func TestTokenScopes_UnreadableScopesAreRefused(t *testing.T) {
	srv, _ := newTestServer(t)
	ctx := t.Context()
	p := &platstore.Project{
		Name: "scoped", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, p))

	for _, scopes := range []string{`not json`, `["read", "frobnicate"]`, `[]`} {
		t.Run(scopes, func(t *testing.T) {
			tok, plaintext, err := srv.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
				UserID: "test-user", WorkspaceID: "test-ws", Name: "broken", ScopesJSON: scopes,
			})
			require.NoError(t, err)
			user, err := srv.AuthStore.GetUser(ctx, "test-user")
			require.NoError(t, err)
			exchanged, err := platauth.GenerateExchangedToken(user, tok, srv.Config.JWTSecret, time.Hour)
			require.NoError(t, err)

			for _, route := range []struct {
				name, method, target string
				body                 any
			}{
				{"flat push (write)", http.MethodPost, "/api/v1/projects/" + p.ID + "/sync/main/push/init", map[string]any{}},
				{"flat ref (read)", http.MethodGet, "/api/v1/projects/" + p.ID + "/sync/main/ref", nil},
				{"context objects (write)", http.MethodPost, "/api/v1/test/" + p.ID + "/context/objects", map[string]any{"objects": []any{}}},
				{"project (read)", http.MethodGet, "/api/v1/test/projects/" + p.ID, nil},
			} {
				for bearer, label := range map[string]string{plaintext: "api token", exchanged: "exchanged jwt"} {
					rec := serve(t, srv, route.method, route.target, bearer, route.body)
					assert.Equal(t, http.StatusUnauthorized, rec.Code, "%s with the %s: %s", route.name, label, rec.Body.String())
					assert.Contains(t, rec.Body.String(), "api_token_scopes_unreadable", "%s with the %s", route.name, label)
				}
			}
		})
	}
}

// ProjectAccessMiddleware refuses scopes it cannot read rather than letting
// the request through unrestricted, should a request reach it with them, on a
// project and on a workspace resource.
func TestScopeRestriction_UnreadableScopesFailClosed(t *testing.T) {
	srv, _ := newTestServer(t)
	called := false
	h := srv.ProjectAccessMiddleware()(func(c *echo.Context) error {
		called = true
		return c.NoContent(http.StatusNoContent)
	})
	for _, onProject := range []bool{true, false} {
		rec := httptest.NewRecorder()
		c := srv.GetEcho().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
		c.Set("user_id", "test-user")
		c.Set("workspace_id", "test-ws")
		c.Set("workspace_role", platauth.RoleOwner)
		c.Set("api_token_scopes", `not json`)
		c.Set("api_token_id", "tok-broken")
		if onProject {
			c.SetPathValues(echo.PathValues{{Name: "id", Value: "no-such-project"}})
		}
		require.NoError(t, h(c))
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Contains(t, rec.Body.String(), "api_token_scopes_unreadable")
	}
	assert.False(t, called, "the handler never runs")
}
