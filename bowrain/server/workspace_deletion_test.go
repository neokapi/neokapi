package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/removal"
	"github.com/neokapi/neokapi/bowrain/service"
)

// remover is what the worker empties deleted workspaces and accounts with.
func (e *addressEnv) remover(t *testing.T) *removal.Remover {
	t.Helper()
	deletions, ok := e.one.AuthStore.(interface {
		removal.Deletions
		removal.Accounts
	})
	require.True(t, ok)
	return &removal.Remover{DB: e.db, Deletions: deletions, Accounts: deletions, Files: e.one.BlobStore}
}

// slugs are the addresses of the workspaces of a person.
func (e *addressEnv) slugs(t *testing.T, token string) []string {
	t.Helper()
	code, body := e.call(t, e.two, token, http.MethodGet, "workspaces", "")
	require.Equal(t, http.StatusOK, code, body)
	var list []struct {
		Slug string `json:"slug"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &list), body)
	slugs := []string{}
	for _, w := range list {
		slugs = append(slugs, w.Slug)
	}
	return slugs
}

// A workspace closes for everybody at once, on every server, and only its owner can
// do that, with its name.
func TestDeleteWorkspace(t *testing.T) {
	e := newAddressEnv(t)
	ctx := t.Context()
	nils, wen, mia := e.person(t, "nils"), e.person(t, "wen"), e.person(t, "mia")
	id := e.workspace(t, e.ada, "fernwell")
	e.workspace(t, e.ada, "harbour")
	require.NoError(t, e.one.AuthStore.AddMember(ctx, id, "nils", platauth.RoleAdmin))
	require.NoError(t, e.one.AuthStore.AddMember(ctx, id, "mia", platauth.RoleMember))
	_, readOnly, err := e.one.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
		UserID: "ada", WorkspaceID: id, Name: "read", ScopesJSON: `["read"]`,
	})
	require.NoError(t, err)
	_, apiToken, err := e.one.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
		UserID: "ada", WorkspaceID: id, Name: "full", ScopesJSON: `["*"]`,
	})
	require.NoError(t, err)
	code, _ := e.call(t, e.two, apiToken, http.MethodGet, "fernwell", "")
	require.Equal(t, http.StatusOK, code)

	for name, c := range map[string]struct {
		token, body string
		code        int
		reason      string
	}{
		"an admin":                         {nils, `{"name":"Fernwell"}`, http.StatusForbidden, codeOwnerOnly},
		"somebody else":                    {wen, `{"name":"Fernwell"}`, http.StatusForbidden, ""},
		"a member":                         {mia, `{"name":"Fernwell"}`, http.StatusForbidden, "insufficient workspace permissions"},
		"a token that only reads":          {readOnly, `{"name":"Fernwell"}`, http.StatusForbidden, "insufficient workspace permissions"},
		"a token of the owner":             {apiToken, `{"name":"Fernwell"}`, http.StatusForbidden, codeOwnerOnly},
		"the owner without the name":       {e.ada, ``, http.StatusUnprocessableEntity, codeNameDiffers},
		"the owner with another name":      {e.ada, `{"name":"fernwell"}`, http.StatusUnprocessableEntity, codeNameDiffers},
		"the owner with something else":    {e.ada, `[]`, http.StatusBadRequest, ""},
		"the owner, in another workspace":  {e.ada, `{"name":"Harbour"}`, http.StatusUnprocessableEntity, codeNameDiffers},
		"the owner, with the address only": {e.ada, `{"slug":"fernwell"}`, http.StatusUnprocessableEntity, codeNameDiffers},
	} {
		code, body := e.call(t, e.one, c.token, http.MethodDelete, "fernwell", c.body)
		assert.Equal(t, c.code, code, "%s: %s", name, body)
		if c.reason != "" {
			assert.Contains(t, body, c.reason, name)
		}
		if c.code == http.StatusForbidden {
			code, page := e.call(t, e.two, c.token, http.MethodGet, "fernwell/deletion", "")
			assert.Equal(t, c.code, code, "%s: %s", name, page)
			assert.JSONEq(t, body, page, "%s gets the same response from the page", name)
		}
	}
	require.Contains(t, e.slugs(t, e.ada), "fernwell")

	code, body := e.call(t, e.one, e.ada, http.MethodDelete, "fernwell", `{"name":" Fernwell "}`)
	require.Equal(t, http.StatusNoContent, code, body)

	for name, token := range map[string]string{"the owner": e.ada, "the admin": nils} {
		code, _ := e.call(t, e.two, token, http.MethodGet, "fernwell", "")
		assert.Equal(t, http.StatusNotFound, code, name)
	}
	code, _ = e.call(t, e.two, apiToken, http.MethodGet, "fernwell", "")
	assert.Equal(t, http.StatusUnauthorized, code, "the token is gone")
	assert.Equal(t, []string{"harbour"}, e.slugs(t, e.ada))
	assert.Empty(t, e.slugs(t, nils))
	code, _ = e.call(t, e.one, e.ada, http.MethodDelete, "fernwell", `{"name":"Fernwell"}`)
	assert.Equal(t, http.StatusNotFound, code, "a second time")
}

// Two requests at the same moment delete it once.
func TestDeleteWorkspace_TwoAtOnce(t *testing.T) {
	e := newAddressEnv(t)
	e.workspace(t, e.ada, "fernwell")
	codes := make([]int, 2)
	var wg sync.WaitGroup
	for i, srv := range []*Server{e.one, e.two} {
		wg.Go(func() {
			req := httptest.NewRequest(http.MethodDelete, "/api/v1/fernwell", strings.NewReader(`{"name":"Fernwell"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+e.ada)
			rec := httptest.NewRecorder()
			srv.GetEcho().ServeHTTP(rec, req)
			codes[i] = rec.Code
		})
	}
	wg.Wait()
	assert.ElementsMatch(t, []int{http.StatusNoContent, http.StatusNotFound}, codes)
}

// A new workspace at the address of a deleted one starts empty and stays its own,
// while the worker still empties the deleted one.
func TestDeleteWorkspace_TheAddressIsFree(t *testing.T) {
	e := newAddressEnv(t)
	ctx := t.Context()
	nils := e.person(t, "nils")
	e.workspace(t, e.ada, "fernwell")
	e.term(t, e.ada, "fernwell", "berth")
	code, body := e.call(t, e.one, e.ada, http.MethodDelete, "fernwell", `{"name":"Fernwell"}`)
	require.Equal(t, http.StatusNoContent, code, body)

	id := e.workspace(t, nils, "fernwell")
	e.term(t, nils, "fernwell", "gangway")
	e.remover(t).Sweep(ctx)

	var left int
	require.NoError(t, e.db.QueryRowContext(ctx, `SELECT count(*) FROM tb_concepts WHERE workspace_id <> $1`, id).Scan(&left))
	assert.Zero(t, left, "nothing of the deleted one is left")
	code, body = e.call(t, e.two, nils, http.MethodGet, "fernwell/concepts", "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "gangway")
	assert.NotContains(t, body, "berth")
	code, body = e.call(t, e.two, nils, http.MethodGet, "fernwell/projects", "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "Help")
}

// A person can delete their personal workspace, also when it is the only one. They
// stay signed in, with no workspace, and can create one.
func TestDeleteWorkspace_TheLastOne(t *testing.T) {
	e := newAddressEnv(t)
	code, body := postJSON(t, e.one.GetEcho(), e.ada, "/api/v1/auth/me/onboarding", `{"slug":"ada"}`)
	require.Equal(t, http.StatusOK, code, "%v", body)
	name, err := json.Marshal(body["name"])
	require.NoError(t, err)

	code, answer := e.call(t, e.one, e.ada, http.MethodDelete, "ada", fmt.Sprintf(`{"name":%s}`, name))
	require.Equal(t, http.StatusNoContent, code, answer)

	assert.Empty(t, e.slugs(t, e.ada))
	code, answer = e.call(t, e.two, e.ada, http.MethodGet, "auth/me", "")
	require.Equal(t, http.StatusOK, code, answer)
	assert.Contains(t, answer, `"onboarded_at":"20`, "the web app opens the page for a person without a workspace")
	e.workspace(t, e.ada, "ada")
	assert.Equal(t, []string{"ada"}, e.slugs(t, e.ada))
}

// The page shows what goes. With the workspace, its subscription ends, the card is
// removed, and nothing that arrives from Stripe later brings a row back.
func TestDeleteWorkspace_WithASubscription(t *testing.T) {
	account := stripetest.New()
	t.Cleanup(account.Close)
	account.AddPrice("price_team", "team", 2000)
	account.Create("customers", stripetest.Object{"id": "cus_1"})
	account.AddCard("cus_1", "visa", "4242", stripetest.CardWorks)
	s := newSignUps(t, func(cfg *Config) {
		cfg.StripeSecretKey, cfg.StripeWebhookSecret = "sk_test_1", stripeTestSecret
		cfg.StripeTeamPriceID = "price_team"
		cfg.StripeOptions = []billing.StripeOption{billing.WithStripeAPI(account.URL)}
	})
	kari := s.person(t, "kari")
	w := s.create(t, kari, "fernwell")
	id := w["id"].(string)
	s.person(t, "ola")
	require.NoError(t, s.AuthStore.AddMember(t.Context(), id, "ola", platauth.RoleMember))
	e := &addressEnv{one: s.Server, two: s.Server, db: s.wsStores.pgDB, secret: s.Config.JWTSecret, ada: kari}
	view := func() string {
		t.Helper()
		code, body := e.call(t, e.one, kari, http.MethodGet, "fernwell/deletion", "")
		require.Equal(t, http.StatusOK, code, body)
		return body
	}
	assert.JSONEq(t, `{"name":"New","projects":0,"other_members":1,"subscribed":false}`, view())
	sub := account.Create("subscriptions", stripetest.Subscription("cus_1", id, "price_team", "team", 2, "active"))
	paid := s.subscription(t, w)
	paid.Status, paid.StripeCustomerID, paid.StripeSubscriptionID = "active", "cus_1", sub
	require.NoError(t, s.BillingStore.UpsertSubscription(t.Context(), paid))
	assert.JSONEq(t, `{"name":"New","projects":0,"other_members":1,"subscribed":true}`, view())

	code, body := e.call(t, e.one, kari, http.MethodDelete, "fernwell", `{"name":"New"}`)
	require.Equal(t, http.StatusNoContent, code, body)
	remover := e.remover(t)
	remover.Payments = s.StripeClient
	remover.Sweep(t.Context())

	assert.Equal(t, "canceled", account.Get(sub)["status"])
	assert.Nil(t, account.All("payment_methods")[0]["customer"], "the card is removed")
	assert.NotNil(t, account.Get("cus_1"), "the customer stays, with the invoices")
	for _, kind := range []string{"customer.subscription.updated", "customer.subscription.deleted"} {
		payload, signature := stripetest.Event(stripeTestSecret, "evt_"+kind, kind, account.Get(sub))
		req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", strings.NewReader(string(payload)))
		req.Header.Set("Stripe-Signature", signature)
		rec := httptest.NewRecorder()
		e.one.GetEcho().ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, "%s: %s", kind, rec.Body)
	}
	for _, table := range []string{"subscriptions", "billing_events", "credit_allocations", "credit_ledger"} {
		var left int
		require.NoError(t, e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM `+table).Scan(&left))
		assert.Zero(t, left, table)
	}
}
