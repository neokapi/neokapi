package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

const testWebhook = "https://app.test/api/webhooks/stripe"

func testAccount(t *testing.T) (*stripetest.Server, *stripe.Client) {
	t.Helper()
	srv := stripetest.New()
	t.Cleanup(srv.Close)
	return srv, stripe.NewClient("sk_test_1", stripe.WithBackends(stripe.NewBackendsWithConfig(&stripe.BackendConfig{
		URL:               stripe.String(srv.URL),
		MaxNetworkRetries: stripe.Int64(0),
	})))
}

// savedPortal is a default configuration as an account can have it: no change of
// the plan or the seats, and pausing is on.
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
			"subscription_update":   stripetest.Object{"enabled": false, "default_allowed_updates": []string{}, "proration_behavior": "none"},
		},
	})
}

func TestProvision_SetsThePortal(t *testing.T) {
	srv, sc := testAccount(t)
	id := savedPortal(srv)

	require.NoError(t, provision(t.Context(), sc, testWebhook, "", false))

	price := map[any]any{}
	product := map[any]any{}
	for _, p := range srv.All("prices") {
		price[p["lookup_key"]], product[p["lookup_key"]] = p["id"], p["product"]
	}
	conf := srv.Get(id)
	assert.Equal(t, "Bowrain", conf["business_profile"].(stripetest.Object)["headline"], "the other settings stay")
	features := conf["features"].(stripetest.Object)
	assert.Equal(t, stripetest.Object{"enabled": true, "allowed_updates": []any{"address", "email", "name", "phone", "tax_id"}}, features["customer_update"])
	assert.Equal(t, stripetest.Object{"enabled": true}, features["invoice_history"])
	assert.Equal(t, stripetest.Object{"enabled": true}, features["payment_method_update"])
	assert.Equal(t, stripetest.Object{"enabled": true, "mode": "at_period_end"}, features["subscription_cancel"])
	assert.Equal(t, stripetest.Object{"enabled": false}, features["subscription_pause"])

	update := features["subscription_update"].(stripetest.Object)
	assert.Equal(t, true, update["enabled"])
	assert.Equal(t, []any{"price", "quantity"}, update["default_allowed_updates"])
	assert.Equal(t, "always_invoice", update["proration_behavior"])
	assert.Equal(t, stripetest.Object{"conditions": []any{stripetest.Object{"type": "decreasing_item_amount"}}}, update["schedule_at_period_end"])
	assert.ElementsMatch(t, []any{
		stripetest.Object{
			"product": product[proLookupKey], "prices": []any{price[proLookupKey]},
			"adjustable_quantity": stripetest.Object{"enabled": false},
		},
		stripetest.Object{
			"product": product[teamLookupKey], "prices": []any{price[teamLookupKey]},
			"adjustable_quantity": stripetest.Object{
				"enabled": true, "minimum": int64(billing.MinSeats),
				"maximum": int64(billing.GetLimit(billing.PlanTeam, billing.LimitMaxCustodians)),
			},
		},
	}, update["products"])
}

// The prices are without VAT, and the products have the code for their VAT.
func TestProvision_Tax(t *testing.T) {
	srv, sc := testAccount(t)
	savedPortal(srv)
	product := srv.Create("products", stripetest.Object{"active": true, "metadata": stripetest.Object{"bowrain_type": "pro"}})
	other := srv.Create("products", stripetest.Object{"active": true, "tax_code": "txcd_10000000", "metadata": stripetest.Object{"bowrain_type": "team"}})
	for key, behavior := range map[string]string{proLookupKey: "unspecified", teamLookupKey: "inclusive"} {
		srv.Create("prices", stripetest.Object{"id": key, "lookup_key": key, "active": true, "tax_behavior": behavior})
	}

	require.NoError(t, provision(t.Context(), sc, testWebhook, "", false))

	assert.Equal(t, taxCode, srv.Get(product)["tax_code"])
	assert.Equal(t, "txcd_10000000", srv.Get(other)["tax_code"], "the operator can set another code")
	behaviors := map[any]any{}
	for _, p := range srv.All("prices") {
		behaviors[p["lookup_key"]] = p["tax_behavior"]
	}
	assert.Equal(t, map[any]any{proLookupKey: "exclusive", teamLookupKey: "inclusive", creditPackLookupKey: "exclusive"}, behaviors)
	assert.Equal(t, taxCode, srv.All("products")[2]["tax_code"])
}

// A second run sends no request that changes something.
func TestProvision_TwiceChangesNothing(t *testing.T) {
	srv, sc := testAccount(t)
	savedPortal(srv)
	require.NoError(t, provision(t.Context(), sc, testWebhook, "", false))
	first := len(srv.Requests())

	require.NoError(t, provision(t.Context(), sc, testWebhook, "", false))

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

		err := provision(t.Context(), sc, testWebhook, "", live)

		require.ErrorIs(t, err, errNoDefaultPortal)
		assert.Contains(t, err.Error(), page)
		assert.Len(t, srv.All("prices"), 3)
		assert.Len(t, srv.All("webhook_endpoints"), 1)

		savedPortal(srv)
		require.NoError(t, provision(t.Context(), sc, testWebhook, "", live))
	}
}

// An endpoint that was registered with fewer events gets all of them.
func TestProvision_AddsMissingWebhookEvents(t *testing.T) {
	srv, sc := testAccount(t)
	savedPortal(srv)
	id := srv.Create("webhook_endpoints", stripetest.Object{"url": testWebhook, "enabled_events": []string{"invoice.paid"}})

	require.NoError(t, provision(t.Context(), sc, testWebhook, "", false))

	var events []string
	for _, e := range srv.Get(id)["enabled_events"].([]any) {
		events = append(events, e.(string))
	}
	assert.Equal(t, strings.Join(webhookEvents, " "), strings.Join(events, " "))
}
