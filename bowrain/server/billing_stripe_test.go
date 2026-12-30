package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

const stripeTestSecret = "whsec_test"

// stripeWorkspace is a workspace on a server with a real database, whose Stripe
// account is in memory.
type stripeWorkspace struct {
	*Server
	stripe *stripetest.Server
	token  string
	slug   string
	id     string
	calls  atomic.Int32
}

func newStripeWorkspace(t *testing.T) *stripeWorkspace {
	t.Helper()
	srv, token, slug, wsID, _ := newProjectMembersTestServer(t)
	store, err := billing.NewPgBillingStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	srv.BillingStore = store
	account := stripetest.New()
	t.Cleanup(account.Close)
	account.AddPrice("price_team", "team", 2000)
	account.AddPrice("price_credits", "", 500)
	srv.Config.StripeTeamPriceID = "price_team"
	srv.Config.StripeCreditPriceID = "price_credits"
	srv.Config.StripePublishableKey = "pk_test_1"
	srv.PlatformConfig = openedPayment()
	w := &stripeWorkspace{Server: srv, stripe: account, token: token, slug: slug, id: wsID}
	w.useStripe()
	return w
}

// openedPayment is the settings of a platform where somebody has opened payment.
func openedPayment() *platformconfig.Service {
	return platformconfig.NewInMemoryService(platformconfig.Defaults{DefaultPlan: "team", TrialDays: 14},
		map[string]any{platformconfig.KeyPaymentOpen: true})
}

// useStripe gives the server a new client of the Stripe account.
func (w *stripeWorkspace) useStripe(opts ...billing.StripeOption) {
	w.StripeClient = billing.NewStripeClient("sk_test_1", append(opts, billing.WithStripeAPI(w.stripe.URL))...)
	w.WebhookHandler = billing.NewWebhookHandler(w.BillingStore, stripeTestSecret)
	w.WebhookHandler.SetSubscriptionReader(w.StripeClient)
	w.WebhookHandler.SetCardSetter(w.StripeClient)
	w.WebhookHandler.SetPlanSyncer(w.planSyncer())
}

func (w *stripeWorkspace) call(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/"+w.slug+"/billing/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+w.token)
	// The rate limit of these routes counts by address.
	n := w.calls.Add(1)
	req.RemoteAddr = fmt.Sprintf("203.0.%d.%d:1", n/250, n%250+1)
	rec := httptest.NewRecorder()
	w.GetEcho().ServeHTTP(rec, req)
	return rec
}

func (w *stripeWorkspace) checkout(t *testing.T, plan string) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, http.MethodPost, "checkout", `{"plan":"`+plan+`","start_now":true,"success_url":"https://app.test/ok","cancel_url":"https://app.test/back"}`)
}

// event delivers a webhook with an object as it was when Stripe sent it.
func (w *stripeWorkspace) event(t *testing.T, id, eventType string, object stripetest.Object) {
	t.Helper()
	payload, signature := stripetest.Event(stripeTestSecret, id, eventType, object)
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", strings.NewReader(string(payload)))
	req.Header.Set("Stripe-Signature", signature)
	rec := httptest.NewRecorder()
	w.GetEcho().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func (w *stripeWorkspace) subscription(t *testing.T) *billing.Subscription {
	t.Helper()
	sub, err := w.BillingStore.GetSubscription(t.Context(), w.id)
	require.NoError(t, err)
	return sub
}

func answerOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return got
}

// A workspace buys Team and then another seat. It has one subscription from the
// start to the end, also when a late event for an ended one arrives.
func TestBilling_ChangeOfPlanKeepsOneSubscription(t *testing.T) {
	w := newStripeWorkspace(t)

	first := answerOf(t, w.checkout(t, "team"))
	assert.Equal(t, "checkout", first["kind"])
	assert.Contains(t, first["checkout_url"], "checkout.stripe.com")

	// The person pays: Stripe starts the subscription and completes the session.
	session := w.stripe.All("checkout/sessions")[0]
	customer := session["customer"].(string)
	assert.Equal(t, customer, w.subscription(t).StripeCustomerID, "the customer is stored before the payment")
	sub := w.stripe.Create("subscriptions", stripetest.Subscription(customer, w.id, "price_team", "team", 1, "active"))
	w.stripe.Update(session["id"].(string), stripetest.Object{"status": "complete", "subscription": sub})
	w.event(t, "evt_1", "checkout.session.completed", stripetest.Object{
		"id": session["id"], "object": "checkout.session", "customer": customer, "subscription": sub, "metadata": session["metadata"],
	})
	require.Equal(t, billing.PlanTeam, w.subscription(t).Plan)

	second := answerOf(t, w.call(t, http.MethodPost, "checkout", `{"plan":"team","seats":2,"start_now":true,"success_url":"https://app.test/ok"}`))
	assert.Equal(t, "manage", second["kind"])
	assert.Contains(t, second["checkout_url"], "billing.stripe.com")
	assert.Len(t, w.stripe.All("checkout/sessions"), 1, "no second subscription is for sale")

	// The seats change in Bowrain, and Stripe sends the event.
	w.stripe.Update(sub, stripetest.Subscription(customer, w.id, "price_team", "team", 2, "active"))
	w.event(t, "evt_2", "customer.subscription.updated", w.stripe.Get(sub))
	old := stripetest.Subscription(customer, w.id, "price_team", "team", 1, "canceled")
	old["id"] = w.stripe.Create("subscriptions", old)
	w.event(t, "evt_3", "customer.subscription.deleted", old)

	got := w.subscription(t)
	assert.Equal(t, billing.PlanTeam, got.Plan)
	assert.Equal(t, 2, got.SeatCount)
	assert.Equal(t, sub, got.StripeSubscriptionID)
	ws, err := w.AuthStore.GetWorkspace(t.Context(), w.id)
	require.NoError(t, err)
	assert.Equal(t, "team", ws.Plan)
}

// Two requests at the same time leave one customer and one page that can be
// paid.
func TestBilling_TwoPurchasesAtTheSameTime(t *testing.T) {
	w := newStripeWorkspace(t)

	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i := range codes {
		wg.Go(func() { codes[i] = w.checkout(t, "team").Code })
	}
	wg.Wait()

	assert.Equal(t, []int{200, 200, 200, 200}, codes)
	assert.Len(t, w.stripe.All("customers"), 1)
	open := 0
	for _, s := range w.stripe.All("checkout/sessions") {
		if s["status"] == "open" {
			open++
		}
	}
	assert.Equal(t, 1, open)
}

// A stored customer that Stripe does not have is replaced, for a plan and for a
// credit pack.
func TestBilling_CustomerThatStripeDoesNotHave(t *testing.T) {
	for name, buy := range map[string]func(*stripeWorkspace) *httptest.ResponseRecorder{
		"a plan": func(w *stripeWorkspace) *httptest.ResponseRecorder { return w.checkout(t, "team") },
		"a credit pack": func(w *stripeWorkspace) *httptest.ResponseRecorder {
			return w.call(t, http.MethodPost, "buy-credits", `{"start_now":true,"success_url":"https://app.test/ok"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newStripeWorkspace(t)
			require.NoError(t, w.BillingStore.SetStripeCustomer(t.Context(), w.id, "cus_other_account"))

			answerOf(t, buy(w))

			customers := w.stripe.All("customers")
			require.Len(t, customers, 1)
			assert.Equal(t, customers[0]["id"], w.subscription(t).StripeCustomerID)
			assert.Equal(t, customers[0]["id"], w.stripe.All("checkout/sessions")[0]["customer"])
		})
	}
}

// While a first payment is processed, a second purchase is rejected with the
// reason.
func TestBilling_PaymentInProgress(t *testing.T) {
	w := newStripeWorkspace(t)
	customer := w.stripe.Create("customers", stripetest.Object{})
	require.NoError(t, w.BillingStore.SetStripeCustomer(t.Context(), w.id, customer))
	w.stripe.Create("subscriptions", stripetest.Subscription(customer, w.id, "price_team", "team", 1, "incomplete"))

	rec := w.checkout(t, "team")

	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "in progress")
}

// Storing the customer changes nothing else, so a trial keeps its plan and its
// end.
func TestBilling_CustomerDuringATrial(t *testing.T) {
	w := newStripeWorkspace(t)
	started, _ := billing.StartTrial(t.Context(), w.BillingStore, "kari", w.id, billing.NewTrial("team", 14), w.planSyncer())
	require.True(t, started)
	before := w.subscription(t)

	answerOf(t, w.checkout(t, "team"))

	after := w.subscription(t)
	assert.Equal(t, billing.PlanTeam, after.Plan)
	assert.Equal(t, "trialing", after.Status)
	assert.Equal(t, before.TrialEndsAt, after.TrialEndsAt)
	assert.NotEmpty(t, after.StripeCustomerID)
}
