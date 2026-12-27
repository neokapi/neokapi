package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	"github.com/neokapi/neokapi/bowrain/service"
)

// The routes that spend the workspace's money or show what it paid answer the
// owner, and an API token of the owner's that may manage the workspace.
func TestBilling_TakesAnOwnerWhoManagesTheWorkspace(t *testing.T) {
	env := newThingsEnv(t)
	srv := env.srv
	srv.BillingStore = &mockBillingStore{}
	account := stripetest.New()
	t.Cleanup(account.Close)
	account.EnableTax()
	srv.StripeClient = billing.NewStripeClient("sk_test_fake", billing.WithTax(), billing.WithStripeAPI(account.URL))
	srv.WebhookHandler = billing.NewWebhookHandler(srv.BillingStore, "whsec_test")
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
		if token := env.jwts[who]; token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.RemoteAddr = map[string]string{
			"read": "203.0.113.1:1", "manage": "203.0.113.2:1", "bound": "203.0.113.3:1", "member": "203.0.113.4:1",
			"admin": "203.0.113.5:1", "owner": "203.0.113.6:1", "full": "203.0.113.7:1",
			"nobody": "203.0.113.8:1",
		}[who]
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec
	}
	// The owner's request has an empty body, for a workspace that pays for no plan.
	for _, route := range []struct {
		method, path string
		owner        int
	}{
		{http.MethodPost, "/billing/checkout", http.StatusBadRequest},
		{http.MethodPost, "/billing/portal", http.StatusBadRequest},
		{http.MethodPost, "/billing/buy-credits", http.StatusBadRequest},
		{http.MethodGet, "/billing/invoices", http.StatusOK},
		{http.MethodGet, "/billing/account", http.StatusOK},
		{http.MethodPost, "/billing/preview", http.StatusBadRequest},
		{http.MethodPost, "/billing/change", http.StatusBadRequest},
		{http.MethodPost, "/billing/cancel", http.StatusConflict},
		{http.MethodPost, "/billing/keep", http.StatusConflict},
		{http.MethodPost, "/billing/pay", http.StatusConflict},
		{http.MethodPut, "/billing/details", http.StatusBadRequest},
		{http.MethodPost, "/billing/payments", http.StatusBadRequest},
		{http.MethodPost, "/billing/payments/finish", http.StatusBadRequest},
	} {
		rec := ask("nobody", route.method, route.path)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "not signed in, %s: %s", route.path, rec.Body.String())
		for _, who := range []string{"read", "manage", "bound", "member", "admin"} {
			rec := ask(who, route.method, route.path)
			assert.Equal(t, http.StatusForbidden, rec.Code, "%s, %s: %s", who, route.path, rec.Body.String())
		}
		for _, who := range []string{"owner", "full"} {
			rec := ask(who, route.method, route.path)
			assert.Equal(t, route.owner, rec.Code, "%s, %s: %s", who, route.path, rec.Body.String())
		}
	}
}
