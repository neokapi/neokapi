package billing

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

func statuses(srv *stripetest.Server, kind string) []any {
	var all []any
	for _, o := range srv.All(kind) {
		all = append(all, o["status"])
	}
	return all
}

// A workspace that is deleted costs nothing from then on, and what was paid stays
// in Stripe for the bookkeeping.
func TestEndCustomer(t *testing.T) {
	srv, client := planPageAccount(t)
	srv.AddCard("cus_1", "visa", "4242", stripetest.CardWorks)
	srv.AddCard("cus_1", "mastercard", "4444", stripetest.CardWorks)
	page, err := client.OpenPlanPage(t.Context(), teamOfThree)
	require.NoError(t, err)
	require.True(t, srv.Pay(srv.All("checkout/sessions")[0]["id"].(string), "visa", "1881", stripetest.CardWorks), page.URL)
	invoices := srv.All("invoices")
	require.NotEmpty(t, invoices)
	// A pack that nobody has paid yet, and somebody else's subscription.
	_, err = client.CreatePaymentCheckout(t.Context(), "cus_1", "price_pack", "https://app.test/", "", nil)
	require.NoError(t, err)
	srv.Create("customers", stripetest.Object{"id": "cus_2"})
	srv.AddCard("cus_2", "visa", "0005", stripetest.CardWorks)
	other := srv.Create("subscriptions", stripetest.Subscription("cus_2", "ws-2", "price_team", "team", 1, "active"))

	for range 2 {
		require.NoError(t, client.EndCustomer(t.Context(), "cus_1"), "it can run again")

		assert.Equal(t, []any{"complete", "expired"}, statuses(srv, "checkout/sessions"))
		assert.Equal(t, []any{"canceled", "active"}, statuses(srv, "subscriptions"))
		assert.Equal(t, "active", srv.Get(other)["status"])
		for _, card := range srv.All("payment_methods") {
			if customer := card["customer"]; customer != nil {
				assert.Equal(t, "cus_2", customer, "every card of the customer is removed")
			}
		}
		assert.NotNil(t, srv.Get("cus_1"))
		assert.Equal(t, invoices, srv.All("invoices"))
	}
}

// A change that is planned for the end of the period would start the
// subscription again.
func TestEndCustomer_WithAPlannedChange(t *testing.T) {
	srv, client := planPageAccount(t)
	sub := srv.Create("subscriptions", stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 3, "active"))
	sched := srv.Create("subscription_schedules", stripetest.Object{"subscription": sub, "status": "active", "customer": "cus_1"})
	srv.Update(sub, stripetest.Object{"schedule": sched})

	require.NoError(t, client.EndCustomer(t.Context(), "cus_1"))

	assert.Equal(t, "canceled", srv.Get(sub)["status"])
	assert.Equal(t, "released", srv.Get(sched)["status"])
}

func TestEndCustomer_ThatStripeDoesNotHave(t *testing.T) {
	srv, client := planPageAccount(t)
	srv.Delete("cus_1")

	assert.NoError(t, client.EndCustomer(t.Context(), "cus_1"))
}

func TestEndCustomer_FailureIsReported(t *testing.T) {
	srv, client := planPageAccount(t)
	sub := srv.Create("subscriptions", stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 3, "active"))
	srv.Fail("DELETE /v1/subscriptions/"+sub, stripetest.Failure{Status: http.StatusInternalServerError, Type: "api_error"})

	assert.ErrorContains(t, client.EndCustomer(t.Context(), "cus_1"), sub)
}

// The invoices of a workspace go to an owner who is still there.
func TestReplaceEmail(t *testing.T) {
	srv, client := planPageAccount(t)
	for id, email := range map[string]any{"cus_ada": "Ada@fernwell.test", "cus_office": "office@fernwell.test", "cus_none": nil} {
		srv.Create("customers", stripetest.Object{"id": id, "email": email})
	}
	emailOf := func(id string) any { return srv.Get(id)["email"] }

	for _, id := range []string{"cus_ada", "cus_office", "cus_none", "cus_unknown"} {
		require.NoError(t, client.ReplaceEmail(t.Context(), id, "ada@fernwell.test", "nils@fernwell.test"), id)
	}
	assert.Equal(t, "nils@fernwell.test", emailOf("cus_ada"))
	assert.Equal(t, "office@fernwell.test", emailOf("cus_office"), "an address that somebody typed stays")
	assert.Nil(t, emailOf("cus_none"))

	require.NoError(t, client.ReplaceEmail(t.Context(), "cus_ada", "nils@fernwell.test", ""))
	assert.Empty(t, emailOf("cus_ada"), "nobody is left with an address")

	srv.Fail("POST /v1/customers/cus_office", stripetest.Failure{Status: http.StatusInternalServerError, Type: "api_error"})
	assert.ErrorContains(t, client.ReplaceEmail(t.Context(), "cus_office", "office@fernwell.test", "nils@fernwell.test"), "email address")
}

// The end of a subscription arrives as an event after its workspace was deleted.
// It must not bring a row of the workspace back.
func TestWebhook_DeletedWorkspaceChangesNothing(t *testing.T) {
	event := func(eventType stripe.EventType, object any) stripe.Event {
		raw, err := json.Marshal(object)
		require.NoError(t, err)
		return stripe.Event{Type: eventType, Data: &stripe.EventData{Raw: raw}}
	}
	workspace := map[string]string{"workspace_id": "ws-1"}
	toConfirm := failedInvoice(t, "sub_team")
	toConfirm.Type = "invoice.payment_action_required"
	for name, event := range map[string]stripe.Event{
		"a purchase that was on its way": event("checkout.session.completed", stripe.CheckoutSession{
			Customer: &stripe.Customer{ID: "cus_1"}, Subscription: &stripe.Subscription{ID: "sub_team"}, Metadata: workspace,
		}),
		"a paid bill": event("invoice.paid", stripe.Invoice{
			Parent: &stripe.InvoiceParent{SubscriptionDetails: &stripe.InvoiceParentSubscriptionDetails{
				Subscription: &stripe.Subscription{ID: "sub_team"}, Metadata: workspace,
			}},
		}),
		"the end of its subscription": subscriptionEvent(t, "customer.subscription.deleted", "sub_team", "team", 3, stripe.SubscriptionStatusCanceled),
		"a change of it":              subscriptionEvent(t, "customer.subscription.updated", "sub_team", "team", 3, stripe.SubscriptionStatusActive),
		"a failed bill":               failedInvoice(t, "sub_team"),
		"a bill to confirm":           toConfirm,
	} {
		t.Run(name, func(t *testing.T) {
			store := &recordingStore{}
			handler := NewWebhookHandler(store, "whsec_test")
			asked := ""
			handler.SetDeletedWorkspaces(func(_ context.Context, id string) (bool, error) {
				asked = id
				return true, nil
			})

			require.NoError(t, handler.dispatch(t.Context(), event))

			assert.Equal(t, "ws-1", asked)
			assert.Empty(t, store.upsertedSubs)
			assert.Empty(t, store.recordedEvts)
		})
	}
}

// An event that cannot be judged is delivered again.
func TestWebhook_DeletedWorkspacesUnknown(t *testing.T) {
	handler := NewWebhookHandler(&recordingStore{}, "whsec_test")
	handler.SetDeletedWorkspaces(func(context.Context, string) (bool, error) { return false, errors.New("no connection") })

	err := handler.dispatch(t.Context(), subscriptionEvent(t, "customer.subscription.updated", "sub_team", "team", 3, stripe.SubscriptionStatusActive))

	assert.ErrorContains(t, err, "no connection")
}

// A customer is in one account of a server with a sandbox, and ends there.
func TestCustomers_OfTwoAccounts(t *testing.T) {
	live, liveClient := planPageAccount(t)
	sandbox, sandboxClient := planPageAccount(t)
	sandbox.Create("customers", stripetest.Object{"id": "cus_test", "email": "old@fernwell.example"})
	sub := sandbox.Create("subscriptions", stripetest.Subscription("cus_test", "ws-1", "price_team", "team", 1, "active"))
	other := live.Create("subscriptions", stripetest.Subscription("cus_1", "ws-2", "price_team", "team", 1, "active"))
	customers, ok := (&UsageHooks{Stripe: liveClient, SandboxStripe: sandboxClient}).Customers()
	require.True(t, ok)

	require.NoError(t, customers.ReplaceEmail(t.Context(), "cus_test", "old@fernwell.example", "new@fernwell.example"))
	assert.Equal(t, "new@fernwell.example", sandbox.Get("cus_test")["email"])

	require.NoError(t, customers.EndCustomer(t.Context(), "cus_test"))
	assert.Equal(t, "canceled", sandbox.Get(sub)["status"])
	assert.Equal(t, "active", live.Get(other)["status"])
	require.NoError(t, customers.EndCustomer(t.Context(), "cus_gone"), "no account has it any more")

	// The customers of the account that sells do not need the sandbox.
	sandbox.Fail("GET /v1/customers/cus_1", stripetest.Failure{Status: http.StatusUnauthorized, Type: "invalid_request_error", Message: "Expired API Key"})
	require.NoError(t, customers.EndCustomer(t.Context(), "cus_1"))
	assert.Equal(t, "canceled", live.Get(other)["status"])

	_, ok = (&UsageHooks{}).Customers()
	assert.False(t, ok)
}

// A worker can have the key of the sandbox alone. The end of a live customer then fails,
// and does not look complete.
func TestCustomers_WithoutTheAccountThatSells(t *testing.T) {
	sandbox, client := planPageAccount(t)
	sub := sandbox.Create("subscriptions", stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 1, "active"))
	customers, ok := (&UsageHooks{SandboxStripe: client}).Customers()
	require.True(t, ok)

	require.ErrorIs(t, customers.EndCustomer(t.Context(), "cus_live"), errNoSellingAccount)
	require.ErrorIs(t, customers.ReplaceEmail(t.Context(), "cus_live", "a@fernwell.test", "b@fernwell.test"), errNoSellingAccount)
	require.NoError(t, customers.EndCustomer(t.Context(), "cus_1"))
	assert.Equal(t, "canceled", sandbox.Get(sub)["status"])
}
