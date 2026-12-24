package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/service"
)

// The routes that spend the workspace's money or show what it paid answer the
// owner, and an API token of the owner's that may manage the workspace.
func TestBilling_TakesAnOwnerWhoManagesTheWorkspace(t *testing.T) {
	env := newThingsEnv(t)
	srv := env.srv
	srv.BillingStore = &mockBillingStore{}
	srv.StripeClient = billing.NewStripeClient("sk_test_fake")
	srv.Config.StripeCreditPriceID = "price_credits"
	for name, scopes := range map[string]string{
		"read": `["read"]`, "manage": `["manage"]`, "bound": `["project:` + env.pid + `:*"]`, "full": `["*"]`,
	} {
		_, token, err := srv.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
			UserID: env.userID(t, "owner"), WorkspaceID: env.wsID, Name: name, ScopesJSON: scopes,
		})
		require.NoError(t, err)
		env.jwts[name] = token
	}
	// Each caller comes from an address of their own, which the rate limit of
	// these routes counts by.
	ask := func(who, method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), method, "/api/v1/"+env.ws+path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+env.jwts[who])
		req.RemoteAddr = map[string]string{
			"read": "203.0.113.1:1", "manage": "203.0.113.2:1", "bound": "203.0.113.3:1", "member": "203.0.113.4:1",
			"admin": "203.0.113.5:1", "owner": "203.0.113.6:1", "full": "203.0.113.7:1",
		}[who]
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/billing/checkout"},
		{http.MethodPost, "/billing/portal"},
		{http.MethodPost, "/billing/buy-credits"},
		{http.MethodGet, "/billing/invoices"},
	} {
		for _, who := range []string{"read", "manage", "bound", "member", "admin"} {
			rec := ask(who, route.method, route.path)
			assert.Equal(t, http.StatusForbidden, rec.Code, "%s, %s: %s", who, route.path, rec.Body.String())
		}
		for _, who := range []string{"owner", "full"} {
			rec := ask(who, route.method, route.path)
			assert.Contains(t, []int{http.StatusOK, http.StatusBadRequest}, rec.Code, "%s, %s: %s", who, route.path, rec.Body.String())
		}
	}
}
