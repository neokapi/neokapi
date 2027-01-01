package main

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

const (
	testWebhook = "https://app.test/api/webhooks/stripe"

	// The keys as they are in the accounts.
	proKey  = "bowrain_pro_monthly"
	teamKey = "bowrain_team_monthly"
)

func testAccount(t *testing.T) (*stripetest.Server, *stripe.Client) {
	t.Helper()
	srv := stripetest.New()
	t.Cleanup(srv.Close)
	return srv, stripe.NewClient("sk_test_1", stripe.WithBackends(stripe.NewBackendsWithConfig(&stripe.BackendConfig{
		URL:               stripe.String(srv.URL),
		MaxNetworkRetries: stripe.Int64(0),
	})))
}

// savedPortal is a default configuration as an account can have it: a customer can
// change the quantity, and pause.
func savedPortal(srv *stripetest.Server) string {
	return srv.Create("billing_portal/configurations", stripetest.Object{
		"object": "billing_portal.configuration", "active": true, "is_default": true,
		"business_profile": stripetest.Object{"headline": "Bowrain"},
		"features": stripetest.Object{
			"customer_update":       stripetest.Object{"enabled": true, "allowed_updates": []string{"email"}},
			"invoice_history":       stripetest.Object{"enabled": true},
			"payment_method_update": stripetest.Object{"enabled": true},
			"subscription_cancel":   stripetest.Object{"enabled": true, "mode": "immediately"},
			"subscription_pause":    stripetest.Object{"enabled": true},
			"subscription_update":   stripetest.Object{"enabled": true, "default_allowed_updates": []string{"quantity"}, "proration_behavior": "always_invoice"},
		},
	})
}

func TestProvision_SetsThePortal(t *testing.T) {
	srv, sc := testAccount(t)
	id := savedPortal(srv)

	require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook}))

	conf := srv.Get(id)
	assert.Equal(t, "Bowrain", conf["business_profile"].(stripetest.Object)["headline"], "the other settings stay")
	features := conf["features"].(stripetest.Object)
	assert.Equal(t, stripetest.Object{"enabled": true, "allowed_updates": []any{"address", "email", "name", "phone", "tax_id"}}, features["customer_update"])
	assert.Equal(t, stripetest.Object{"enabled": true}, features["invoice_history"])
	assert.Equal(t, stripetest.Object{"enabled": true}, features["payment_method_update"])
	assert.Equal(t, stripetest.Object{"enabled": true, "mode": "at_period_end"}, features["subscription_cancel"])
	assert.Equal(t, stripetest.Object{"enabled": false}, features["subscription_pause"])

	assert.Equal(t, false, features["subscription_update"].(stripetest.Object)["enabled"], "a workspace has one subscription, without a quantity")
}

// Each plan that a customer can buy gets a product and a price, with what the server and
// the webhook read.
func TestProvision_CreatesEachPlan(t *testing.T) {
	srv, sc := testAccount(t)
	savedPortal(srv)

	require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook}))

	for key, want := range map[string]struct {
		product  string
		cents    float64
		metadata stripetest.Object
	}{
		proKey:                      {"Bowrain Pro", 900, stripetest.Object{"bowrain_plan": "pro"}},
		teamKey:                     {"Bowrain Team", 4900, stripetest.Object{"bowrain_plan": "team"}},
		billing.CreditPackLookupKey: {"Bowrain Credits 1M", 1500, stripetest.Object{"bowrain_credits": "1000000"}},
	} {
		price := priceOf(t, srv, key)
		assert.Equal(t, want.product, srv.Get(price["product"].(string))["name"])
		assert.InDelta(t, want.cents, price["unit_amount"], 0)
		assert.Equal(t, want.metadata, price["metadata"])
	}
}

// priceOf returns the price that has a lookup key.
func priceOf(t *testing.T, srv *stripetest.Server, key string) stripetest.Object {
	t.Helper()
	for _, p := range srv.All("prices") {
		if p["lookup_key"] == key {
			return p
		}
	}
	require.Fail(t, "no price has the key", key)
	return nil
}

// A price with another amount stays until the run has -new-prices. Then the next
// customers get a new price, and the one before stays active for those who have it.
func TestProvision_ANewAmount(t *testing.T) {
	srv, sc := testAccount(t)
	savedPortal(srv)
	srv.Create("prices", stripetest.Object{"id": "price_before", "lookup_key": teamKey, "active": true, "unit_amount": 2000, "tax_behavior": "exclusive", "metadata": stripetest.Object{"bowrain_plan": "team"}})

	printed := output(t, func() { require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook})) })
	assert.Contains(t, printed, "-new-prices")
	assert.Equal(t, "price_before", priceOf(t, srv, teamKey)["id"])

	require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook, newPrices: true}))
	assert.InDelta(t, 4900, priceOf(t, srv, teamKey)["unit_amount"], 0)
	assert.Nil(t, srv.Get("price_before")["lookup_key"])
	assert.Equal(t, true, srv.Get("price_before")["active"])

	first := len(srv.Requests())
	require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook, newPrices: true}))
	assert.Empty(t, srv.Requests()[first:], "the amounts are right now")
}

// Stripe sells only a product with a code for its VAT, and adds the VAT to a price
// without it. Both are set on what an account has already.
func TestProvision_Tax(t *testing.T) {
	srv, sc := testAccount(t)
	savedPortal(srv)
	team := srv.Create("products", stripetest.Object{"active": true, "metadata": stripetest.Object{"bowrain_type": "team"}})
	pack := srv.Create("products", stripetest.Object{"active": true, "tax_code": "txcd_10000000", "metadata": stripetest.Object{"bowrain_type": "credit_pack"}})
	srv.Create("prices", stripetest.Object{"id": "price_team", "lookup_key": teamKey, "active": true, "tax_behavior": "unspecified"})

	require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook}))

	assert.Equal(t, taxCode, srv.Get(team)["tax_code"])
	assert.Equal(t, taxCode, srv.Get(pack)["tax_code"])
	behaviors := map[any]any{}
	for _, p := range srv.All("prices") {
		behaviors[p["lookup_key"]] = p["tax_behavior"]
	}
	assert.Equal(t, map[any]any{proKey: "exclusive", teamKey: "exclusive", billing.CreditPackLookupKey: "exclusive"}, behaviors)
}

// An account that was set up earlier gets the names and the metadata of today. The
// payment form and the invoices show the name of a product.
func TestProvision_RepairsNamesAndMetadata(t *testing.T) {
	srv, sc := testAccount(t)
	savedPortal(srv)
	team := srv.Create("products", stripetest.Object{"active": true, "name": "Bowrain Team", "tax_code": taxCode, "metadata": stripetest.Object{"bowrain_type": "team"}})
	pack := srv.Create("products", stripetest.Object{"active": true, "name": "Bowrain Credits 200K", "tax_code": taxCode, "metadata": stripetest.Object{"bowrain_type": "credit_pack"}})
	srv.Create("prices", stripetest.Object{"id": "price_pack", "lookup_key": billing.CreditPackLookupKey, "active": true, "unit_amount": 1500, "tax_behavior": "exclusive", "metadata": stripetest.Object{"bowrain_credits": "200000", "note": "kept"}})

	require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook}))

	assert.Equal(t, stripetest.Object{"bowrain_credits": "1000000", "note": "kept"}, srv.Get("price_pack")["metadata"])
	assert.Equal(t, "Bowrain Team", srv.Get(team)["name"])
	assert.Equal(t, "Bowrain Credits 1M", srv.Get(pack)["name"])
	assert.Equal(t, taxCode, srv.Get(pack)["tax_code"])
}

// A price with the VAT in it stops the run: Stripe cannot change it, and the
// server would sell at a price that is lower by the VAT.
func TestProvision_StopsAtAPriceWithVAT(t *testing.T) {
	srv, sc := testAccount(t)
	savedPortal(srv)
	srv.Create("prices", stripetest.Object{"id": "price_team", "lookup_key": teamKey, "active": true, "tax_behavior": "inclusive"})

	err := provision(t.Context(), sc, target{webhookURL: testWebhook})

	require.ErrorContains(t, err, "price_team")
	require.ErrorContains(t, err, "tax_behavior=inclusive")
	assert.Equal(t, "inclusive", srv.Get("price_team")["tax_behavior"])
	assert.Empty(t, srv.All("webhook_endpoints"), "nothing after it is set up")
}

// A second run sends no request that changes something.
func TestProvision_TwiceChangesNothing(t *testing.T) {
	srv, sc := testAccount(t)
	savedPortal(srv)
	require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook}))
	first := len(srv.Requests())

	require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook}))

	assert.Empty(t, srv.Requests()[first:])
}

// Without a default configuration, the rest is done, and the error has the page
// that creates it. The next run sets it.
func TestProvision_WithoutADefaultPortal(t *testing.T) {
	for live, page := range map[bool]string{
		false: "https://dashboard.stripe.com/test/settings/billing/portal",
		true:  "https://dashboard.stripe.com/settings/billing/portal",
	} {
		srv, sc := testAccount(t)
		srv.Create("billing_portal/configurations", stripetest.Object{"active": true, "is_default": false})

		err := provision(t.Context(), sc, target{webhookURL: testWebhook, live: live})

		require.ErrorIs(t, err, errNoDefaultPortal)
		assert.Contains(t, err.Error(), page)
		assert.Len(t, srv.All("prices"), 3)
		assert.Len(t, srv.All("webhook_endpoints"), 1)

		savedPortal(srv)
		require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook, live: live}))
	}
}

// An endpoint that was registered with fewer events gets all of them.
func TestProvision_AddsMissingWebhookEvents(t *testing.T) {
	srv, sc := testAccount(t)
	savedPortal(srv)
	id := srv.Create("webhook_endpoints", stripetest.Object{"url": testWebhook, "enabled_events": []string{"invoice.paid"}})

	require.NoError(t, provision(t.Context(), sc, target{webhookURL: testWebhook}))

	var events []string
	for _, e := range srv.Get(id)["enabled_events"].([]any) {
		events = append(events, e.(string))
	}
	assert.Equal(t, strings.Join(webhookEvents, " "), strings.Join(events, " "))
}

// The settings and the parameters of the sandbox have names of their own, so a run for
// the sandbox never prints a command that replaces a live value.
func TestProvision_PrintsTheNamesOfTheAccount(t *testing.T) {
	for _, tt := range []struct {
		url           string
		live          bool
		names, others []string
	}{
		{testWebhook, true,
			[]string{"\nSTRIPE_PUBLISHABLE_KEY=", "/bowrain/prod/stripe-secret-key ", "/bowrain/prod/stripe-webhook-secret "},
			[]string{"SANDBOX", "sandbox"}},
		{testWebhook + "/sandbox", false,
			[]string{"\nSTRIPE_SANDBOX_PUBLISHABLE_KEY=", "/bowrain/prod/stripe-sandbox-secret-key ", "/bowrain/prod/stripe-sandbox-webhook-secret "},
			[]string{"\nSTRIPE_PUBLISHABLE_KEY=", "/bowrain/prod/stripe-secret-key ", "/bowrain/prod/stripe-webhook-secret "}},
	} {
		srv, sc := testAccount(t)
		savedPortal(srv)
		printed := output(t, func() {
			require.NoError(t, provision(t.Context(), sc, target{webhookURL: tt.url, env: "prod", live: tt.live}))
		})
		for _, name := range tt.names {
			assert.Contains(t, printed, name)
		}
		for _, name := range tt.others {
			assert.NotContains(t, strings.ReplaceAll(printed, tt.url, ""), name)
		}
	}
}

// output returns what f prints.
func output(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	stdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = stdout }()
	printed := make(chan string)
	go func() {
		all, _ := io.ReadAll(r)
		printed <- string(all)
	}()
	f()
	_ = w.Close()
	return <-printed
}

func TestCheckTarget(t *testing.T) {
	sandbox := testWebhook + "/sandbox"
	for name, tc := range map[string]struct {
		url, env string
		live     bool
		want     string
	}{
		"live":                              {testWebhook, "prod", true, ""},
		"live without an address":           {"", "prod", true, ""},
		"live at the address of the other":  {sandbox, "prod", true, "the key is live"},
		"the sandbox of prod":               {sandbox, "prod", false, ""},
		"a test key as the live key":        {testWebhook, "prod", false, "test key"},
		"a test key without an address":     {"", "prod", false, "test key"},
		"a slash after the sandbox":         {sandbox + "/", "prod", false, "slash"},
		"a test key on a server of its own": {testWebhook, "dev", false, ""},
		"a test key, nothing to store":      {testWebhook, "", false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			err := checkTarget(tc.url, tc.env, tc.live)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tc.want)
		})
	}
}
