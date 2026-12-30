package billing

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

func planPageAccount(t *testing.T) (*stripetest.Server, *StripeClient) {
	t.Helper()
	srv := stripetest.New()
	srv.AddPrice("price_team", "team", 2000)
	srv.AddPrice("price_pack", "", 500)
	t.Cleanup(srv.Close)
	srv.Create("customers", stripetest.Object{"id": "cus_1"})
	return srv, NewStripeClient("sk_test_1", WithStripeAPI(srv.URL))
}

var teamOfThree = PlanRequest{
	WorkspaceID: "ws-1",
	CustomerID:  "cus_1",
	Plan:        PlanTeam,
	PriceID:     "price_team",
	Seats:       3,
	SuccessURL:  "https://app.test/acme/settings/billing?success=true",
	CancelURL:   "https://app.test/acme/settings/billing",
}

// What the status of the subscription a workspace has means for a purchase. No
// status leads to a second subscription.
func TestOpenPlanPage_ByStatus(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   PlanPageKind
	}{
		{"active", PlanPageManage},
		{"trialing", PlanPageManage},
		{"past_due", PlanPageManage},
		{"unpaid", PlanPageManage},
		{"paused", PlanPageManage},
		{"canceled", PlanPageCheckout},
		{"incomplete_expired", PlanPageCheckout},
	} {
		t.Run(tc.status, func(t *testing.T) {
			srv, client := planPageAccount(t)
			srv.Create("subscriptions", stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 1, tc.status))

			page, err := client.OpenPlanPage(t.Context(), teamOfThree)

			require.NoError(t, err)
			assert.Equal(t, tc.want, page.Kind)
			if tc.want == PlanPageCheckout {
				assert.Contains(t, page.URL, "checkout.stripe.com")
				assert.Len(t, srv.All("checkout/sessions"), 1)
			} else {
				assert.Contains(t, page.URL, "billing.stripe.com")
				assert.Empty(t, srv.All("checkout/sessions"), "a second subscription must not be for sale")
			}
		})
	}
}

// While a first payment is processed, the workspace has neither a subscription
// to change nor the place for a new one.
func TestOpenPlanPage_FirstPaymentInProgress(t *testing.T) {
	srv, client := planPageAccount(t)
	srv.Create("subscriptions", stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 1, "incomplete"))

	_, err := client.OpenPlanPage(t.Context(), teamOfThree)

	_, refused := refusal.Of(err)
	assert.True(t, refused, "%v", err)
	assert.Empty(t, srv.All("checkout/sessions"))
}

// Seats change only in Bowrain, so the page has the subscription and no change of it.
func TestOpenPlanPage_ShowsTheSubscription(t *testing.T) {
	for name, change := range map[string]stripetest.Object{
		"it has the wanted plan and seats":  stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 3, "active"),
		"it is canceled for a date":         {"cancel_at": 1893456000},
		"a change is scheduled for a date":  {"schedule": "sub_sched_1"},
		"it is canceled for the period end": {"cancel_at_period_end": true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, client := planPageAccount(t)
			id := srv.Create("subscriptions", stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 1, "active"))
			srv.Update(id, change)

			page, err := client.OpenPlanPage(t.Context(), teamOfThree)

			require.NoError(t, err)
			assert.Equal(t, PlanPageManage, page.Kind)
			portal := srv.All("billing_portal/sessions")
			require.Len(t, portal, 1)
			assert.NotContains(t, portal[0], "flow_data")
		})
	}
}

// With two open subscriptions, the account is that of the one the workspace has.
func TestAccountOf_TheWorkspacesSubscription(t *testing.T) {
	srv, client := planPageAccount(t)
	srv.Create("subscriptions", stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 1, "active"))
	current := srv.Create("subscriptions", stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 2, "active"))
	srv.Create("subscriptions", stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 1, "active"))

	_, state, err := client.AccountOf(t.Context(), "cus_1", current)
	require.NoError(t, err)
	assert.Equal(t, current, state.ID)
}

// A payment page left open in another tab ends when a new one opens, so that
// only one of them can be paid. The one for a credit pack stays.
func TestOpenPlanPage_EndsTheEarlierPage(t *testing.T) {
	srv, client := planPageAccount(t)
	first, err := client.OpenPlanPage(t.Context(), teamOfThree)
	require.NoError(t, err)
	_, err = client.CreatePaymentCheckout(t.Context(), "cus_1", "price_pack", "https://app.test/", "", nil)
	require.NoError(t, err)

	second, err := client.OpenPlanPage(t.Context(), teamOfThree)
	require.NoError(t, err)

	assert.NotEqual(t, first.URL, second.URL)
	var statuses []any
	for _, s := range srv.All("checkout/sessions") {
		statuses = append(statuses, s["status"])
	}
	assert.Equal(t, []any{"expired", "open", "open"}, statuses)
}

// An earlier page that Stripe does not end could still be paid, so no new one
// opens.
func TestOpenPlanPage_EarlierPageStaysOpen(t *testing.T) {
	srv, client := planPageAccount(t)
	_, err := client.OpenPlanPage(t.Context(), teamOfThree)
	require.NoError(t, err)
	id := srv.All("checkout/sessions")[0]["id"].(string)
	srv.Fail("POST /v1/checkout/sessions/"+id+"/expire", stripetest.Failure{Status: http.StatusInternalServerError, Type: "api_error"})

	_, err = client.OpenPlanPage(t.Context(), teamOfThree)

	require.Error(t, err)
	assert.Len(t, srv.All("checkout/sessions"), 1)
}

// A customer that Stripe does not have is reported as such, so that the caller
// creates another one.
func TestOpenPlanPage_CustomerIsGone(t *testing.T) {
	srv, client := planPageAccount(t)
	srv.Delete("cus_1")

	_, err := client.OpenPlanPage(t.Context(), teamOfThree)

	assert.ErrorIs(t, err, ErrNoStripeCustomer)
}

// A new subscription has the workspace in the metadata of the session and of the
// subscription, by which the webhooks find the workspace.
func TestOpenPlanPage_NewSubscription(t *testing.T) {
	srv, client := planPageAccount(t)

	page, err := client.OpenPlanPage(t.Context(), teamOfThree)
	require.NoError(t, err)

	assert.Equal(t, PlanPageCheckout, page.Kind)
	sess := srv.All("checkout/sessions")[0]
	metadata := stripetest.Object{"workspace_id": "ws-1", "plan": "team", "seats": "3"}
	assert.Equal(t, metadata, sess["metadata"])
	assert.Equal(t, stripetest.Object{"metadata": metadata}, sess["subscription_data"])
	assert.Equal(t, []any{stripetest.Object{"price": "price_team", "quantity": int64(3)}}, sess["line_items"])
	assert.Equal(t, "cus_1", sess["customer"])
}
