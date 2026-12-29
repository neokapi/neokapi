package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

const sandboxTestSecret = "whsec_sandbox"

// twoAccounts is a server with an account of Stripe that sells and with a sandbox. The
// ids of the prices differ, so a request to the wrong account fails.
type twoAccounts struct {
	signUps
	live, sandbox *stripetest.Server
	admin         string
}

func newTwoAccounts(t *testing.T, change ...func(*Config)) twoAccounts {
	t.Helper()
	live, sandbox := stripetest.New(), stripetest.New()
	t.Cleanup(live.Close)
	t.Cleanup(sandbox.Close)
	sandbox.CountFrom(1000)
	live.AddPrice("price_live", "team", 2000)
	live.AddPrice("price_live_pack", "", 500)
	sandbox.AddPrice("price_test", "team", 2000)
	sandbox.AddPrice("price_test_pack", "", 500)
	s := newSignUps(t, append([]func(*Config){withAdmin, func(cfg *Config) {
		cfg.StripeSecretKey, cfg.StripeWebhookSecret = "sk_live_1", stripeTestSecret
		cfg.StripeTeamPriceID, cfg.StripeCreditPriceID = "price_live", "price_live_pack"
		cfg.StripePublishableKey = "pk_live_1"
		cfg.StripeOptions = []billing.StripeOption{billing.WithStripeAPI(live.URL)}
		cfg.StripeSandbox = StripeSandboxConfig{
			SecretKey: "sk_test_1", WebhookSecret: sandboxTestSecret,
			TeamPriceID: "price_test", CreditPriceID: "price_test_pack", PublishableKey: "pk_test_1",
			Options: []billing.StripeOption{billing.WithStripeAPI(sandbox.URL)},
		}
	}}, change...)...)
	return twoAccounts{s, live, sandbox, s.person(t, "admin")}
}

// put sets the sandbox of a workspace, as a person does it in ctrl.
func (s twoAccounts) put(t *testing.T, w map[string]any, sandbox bool) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]bool{"sandbox": sandbox})
	require.NoError(t, err)
	return callWithToken(t, s.Server, s.admin, http.MethodPut, "/api/admin/workspaces/"+w["id"].(string)+"/stripe-sandbox", string(body))
}

func (s twoAccounts) set(t *testing.T, w map[string]any, sandbox bool) {
	t.Helper()
	code, got := s.put(t, w, sandbox)
	require.Equal(t, http.StatusOK, code, "%v", got)
	require.Equal(t, sandbox, got["sandbox"])
}

func (s twoAccounts) billing(t *testing.T, w map[string]any, method, path, body string) (int, map[string]any) {
	t.Helper()
	return callWithToken(t, s.Server, s.admin, method, "/api/v1/"+w["slug"].(string)+"/billing"+path, body)
}

// pay buys with the payment form in the account, and finishes it on the page.
func (s twoAccounts) pay(t *testing.T, w map[string]any, account *stripetest.Server, form string) string {
	t.Helper()
	code, got := s.billing(t, w, http.MethodPost, "/payments", form)
	require.Equal(t, http.StatusOK, code, "%v", got)
	id := got["id"].(string)
	require.True(t, account.Pay(id, "visa", "4242", stripetest.CardWorks))
	code, got = s.billing(t, w, http.MethodPost, "/payments/finish", `{"id":"`+id+`"}`)
	require.Equal(t, http.StatusOK, code, "%v", got)
	return id
}

const (
	teamForm = `{"kind":"plan","plan":"team","seats":1,"return_url":"https://app.test/billing"}`
	packForm = `{"kind":"credit_pack","return_url":"https://app.test/billing"}`
)

// deliver sends an event to a webhook address, signed with a secret.
func (s twoAccounts) deliver(t *testing.T, path, secret, id, eventType string, object stripetest.Object) int {
	t.Helper()
	payload, signature := stripetest.Event(secret, id, eventType, object)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(payload)))
	req.Header.Set("Stripe-Signature", signature)
	rec := httptest.NewRecorder()
	s.GetEcho().ServeHTTP(rec, req)
	return rec.Code
}

const (
	liveHook    = "/api/webhooks/stripe"
	sandboxHook = "/api/webhooks/stripe/sandbox"
)

// While payment is closed, a workspace in the sandbox buys Team and credits with a test
// card. Nothing of it reaches the account that sells, and no other workspace can buy.
func TestStripeSandbox_BuysWhilePaymentIsClosed(t *testing.T) {
	s := newTwoAccounts(t)
	tests, other := s.onboard(t, s.admin, "tests"), s.create(t, s.admin, "fernwell")
	s.set(t, tests, true)

	code, got := s.billing(t, tests, http.MethodGet, "", "")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, got["payment_open"])
	assert.Equal(t, true, got["subscription"].(map[string]any)["sandbox"])
	assert.NotEmpty(t, got["subscription"].(map[string]any)["trial_ends_at"], "the trial of a test has its end")
	_, got = s.billing(t, tests, http.MethodGet, "/plans", "")
	assert.Equal(t, "pk_test_1", got["publishable_key"])
	assert.Equal(t, true, got["credit_pack"].(map[string]any)["purchasable"])

	s.pay(t, tests, s.sandbox, teamForm)
	before, err := s.BillingStore.CheckCredits(t.Context(), tests["id"].(string))
	require.NoError(t, err)
	s.pay(t, tests, s.sandbox, packForm)
	after, err := s.BillingStore.CheckCredits(t.Context(), tests["id"].(string))
	require.NoError(t, err)

	sub := s.subscription(t, tests)
	assert.Equal(t, billing.PlanTeam, sub.Plan)
	assert.Equal(t, "active", sub.Status)
	assert.True(t, sub.Sandbox, "a purchase leaves the account as it is")
	assert.Equal(t, int64(billing.CreditPackCredits), after-before)
	assert.Empty(t, s.live.All("customers"))
	assert.Empty(t, s.live.All("checkout/sessions"))
	metrics, err := s.BillingStore.GetPlatformMetrics(t.Context())
	require.NoError(t, err)
	assert.Zero(t, metrics.MRR, "a test card is no revenue")
	for _, sent := range s.sent() {
		assert.NotContains(t, []any{analytics.EventCheckoutStarted, analytics.EventCheckoutCompleted, analytics.EventTrialConverted}, sent["event"])
	}

	code, got = s.billing(t, other, http.MethodPost, "/payments", teamForm)
	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.Equal(t, errPaymentClosed, got["error"])
	_, got = s.billing(t, other, http.MethodGet, "/plans", "")
	assert.Equal(t, "pk_live_1", got["publishable_key"])
	assert.Equal(t, false, got["credit_pack"].(map[string]any)["purchasable"])
}

// Every request about the plan goes to the sandbox.
func TestStripeSandbox_ManagesThePlan(t *testing.T) {
	s := newTwoAccounts(t)
	w := s.onboard(t, s.admin, "tests")
	s.set(t, w, true)
	s.pay(t, w, s.sandbox, teamForm)

	code, preview := s.billing(t, w, http.MethodPost, "/preview", `{"plan":"team","seats":3}`)
	require.Equal(t, http.StatusOK, code, "%v", preview)
	change, err := json.Marshal(preview)
	require.NoError(t, err)
	for path, body := range map[string]string{
		"/change": string(change),
		"/portal": `{"return_url":"https://app.test/billing"}`,
	} {
		code, got := s.billing(t, w, http.MethodPost, path, body)
		assert.Equal(t, http.StatusOK, code, "%s: %v", path, got)
	}
	for _, path := range []string{"/cancel", "/keep"} {
		code, got := s.billing(t, w, http.MethodPost, path, `{}`)
		assert.Equal(t, http.StatusOK, code, "%s: %v", path, got)
	}
	code, got := s.billing(t, w, http.MethodGet, "/invoices", "")
	assert.Equal(t, http.StatusOK, code)
	assert.NotEmpty(t, got["invoices"])
	_, got = s.billing(t, w, http.MethodGet, "/account", "")
	assert.NotNil(t, got["subscription"])
	assert.Empty(t, s.live.All("customers"))
}

// An event of one account changes no workspace of the other, and an event with the
// signature of the other account is rejected.
func TestStripeSandbox_EventsStayInTheirAccount(t *testing.T) {
	s := newTwoAccounts(t)
	s.openPayment(t)
	tests, sold := s.onboard(t, s.admin, "tests"), s.create(t, s.admin, "fernwell")
	s.set(t, tests, true)
	s.pay(t, tests, s.sandbox, teamForm)
	s.pay(t, sold, s.live, teamForm)
	testsID, soldID := tests["id"].(string), sold["id"].(string)
	ended := func(w string) stripetest.Object {
		return stripetest.Subscription("cus_x", w, "price_x", "team", 1, "canceled")
	}
	bought := func(id, w string) stripetest.Object {
		return stripetest.Object{"id": id, "payment_status": "paid", "metadata": stripetest.Object{"workspace_id": w, "type": "credit_pack"}}
	}
	balance := func(w string) int64 {
		got, err := s.BillingStore.CheckCredits(t.Context(), w)
		require.NoError(t, err)
		return got
	}
	had := map[string]int64{testsID: balance(testsID), soldID: balance(soldID)}

	assert.Equal(t, http.StatusOK, s.deliver(t, sandboxHook, sandboxTestSecret, "evt_1", "customer.subscription.deleted", ended(soldID)))
	assert.Equal(t, http.StatusOK, s.deliver(t, sandboxHook, sandboxTestSecret, "evt_2", "checkout.session.completed", bought("cs_1", soldID)))
	assert.Equal(t, http.StatusOK, s.deliver(t, liveHook, stripeTestSecret, "evt_3", "customer.subscription.deleted", ended(testsID)))
	assert.Equal(t, http.StatusOK, s.deliver(t, liveHook, stripeTestSecret, "evt_4", "checkout.session.completed", bought("cs_2", testsID)))
	assert.Equal(t, http.StatusBadRequest, s.deliver(t, liveHook, sandboxTestSecret, "evt_5", "checkout.session.completed", bought("cs_3", soldID)))
	assert.Equal(t, http.StatusBadRequest, s.deliver(t, sandboxHook, stripeTestSecret, "evt_6", "checkout.session.completed", bought("cs_4", testsID)))
	for _, w := range []map[string]any{tests, sold} {
		assert.Equal(t, billing.PlanTeam, s.subscription(t, w).Plan)
		assert.Equal(t, had[w["id"].(string)], balance(w["id"].(string)))
	}

	// The events of its own account do.
	assert.Equal(t, http.StatusOK, s.deliver(t, sandboxHook, sandboxTestSecret, "evt_7", "checkout.session.completed", bought("cs_5", testsID)))
	assert.Equal(t, had[testsID]+billing.CreditPackCredits, balance(testsID))
}

// On a server whose two webhook addresses are in one account of Stripe, each gets every
// event. The one that ignores an event does not hide it from the other.
func TestStripeSandbox_OneEventAtBothAddresses(t *testing.T) {
	s := newTwoAccounts(t)
	s.openPayment(t)
	w := s.onboard(t, s.admin, "fernwell")
	s.pay(t, w, s.live, teamForm)
	sub := s.live.All("subscriptions")[0]
	s.live.Update(sub["id"].(string), stripetest.Object{"status": "canceled"})
	ended := s.live.Get(sub["id"].(string))

	assert.Equal(t, http.StatusOK, s.deliver(t, sandboxHook, sandboxTestSecret, "evt_1", "customer.subscription.deleted", ended))
	assert.Equal(t, billing.PlanTeam, s.subscription(t, w).Plan)
	assert.Equal(t, http.StatusOK, s.deliver(t, liveHook, stripeTestSecret, "evt_1", "customer.subscription.deleted", ended))
	assert.Equal(t, billing.PlanNone, s.subscription(t, w).Plan)
}

// The page finishes a form just after an administrator took the workspace out. The
// credits of the test card do not reach it.
func TestStripeSandbox_FormFinishedAfterLeaving(t *testing.T) {
	s := newTwoAccounts(t)
	w := s.onboard(t, s.admin, "tests")
	id := w["id"].(string)
	s.set(t, w, true)
	code, got := s.billing(t, w, http.MethodPost, "/payments", packForm)
	require.Equal(t, http.StatusOK, code, "%v", got)
	require.True(t, s.sandbox.Pay(got["id"].(string), "visa", "4242", stripetest.CardWorks))
	form, err := s.sandboxAccount.client.PaymentFormState(t.Context(), got["id"].(string))
	require.NoError(t, err)
	s.set(t, w, false)
	before, err := s.BillingStore.CheckCredits(t.Context(), id)
	require.NoError(t, err)

	_, err = s.sandboxAccount.webhooks.FinishPayment(t.Context(), form)
	require.NoError(t, err)

	after, err := s.BillingStore.CheckCredits(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

// Payment opens for the others while a workspace is in the sandbox. It has the days of a
// trial after it leaves, as they do.
func TestStripeSandbox_LeavesWithTheDaysOfATrial(t *testing.T) {
	s := newTwoAccounts(t)
	w := s.onboard(t, s.admin, "tests")
	s.set(t, w, true)
	sub := s.subscription(t, w)
	*sub.TrialEndsAt = time.Now().Add(time.Hour)
	require.NoError(t, s.BillingStore.UpsertSubscription(t.Context(), sub))
	s.openPayment(t)

	s.set(t, w, false)

	sub = s.subscription(t, w)
	assert.Equal(t, "trialing", sub.Status)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 14), *sub.TrialEndsAt, time.Minute)
}

// The trial of a workspace in the sandbox ends while payment is closed, and the
// workspace is read-only until it subscribes there. Every other trial goes on.
func TestStripeSandbox_TheTrialEnds(t *testing.T) {
	s := newTwoAccounts(t)
	tests, other := s.onboard(t, s.admin, "tests"), s.create(t, s.admin, "fernwell")
	s.set(t, tests, true)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 14), *s.subscription(t, tests).TrialEndsAt, time.Minute)

	s.endTrials(t)
	s.assertInTrial(t, other)
	for range 2 {
		// A request to the workspace starts no other trial.
		_, got := s.billing(t, tests, http.MethodGet, "", "")
		assert.Equal(t, "trial_ended", got["read_only"].(map[string]any)["reason"])
	}
	code, got := callWithToken(t, s.Server, s.admin, http.MethodPost, "/api/v1/"+tests["slug"].(string)+"/tokens", `{"name":"ci"}`)
	assert.Equal(t, http.StatusForbidden, code, "%v", got)

	s.pay(t, tests, s.sandbox, teamForm)
	_, got = s.billing(t, tests, http.MethodGet, "", "")
	assert.Nil(t, got["read_only"])
}

// A workspace that leaves the sandbox has no plan of it, and its customer there is
// ended. It is then as any other workspace.
func TestStripeSandbox_Leave(t *testing.T) {
	for name, open := range map[string]bool{"payment is closed": false, "payment is open": true} {
		t.Run(name, func(t *testing.T) {
			s := newTwoAccounts(t)
			w := s.onboard(t, s.admin, "tests")
			if open {
				s.openPayment(t)
			}
			s.set(t, w, true)
			s.pay(t, w, s.sandbox, teamForm)
			subscriptions := s.sandbox.All("subscriptions")

			s.set(t, w, false)

			assert.Equal(t, []any{"canceled"}, []any{s.sandbox.Get(subscriptions[0]["id"].(string))["status"]})
			sub := s.subscription(t, w)
			assert.False(t, sub.Sandbox)
			assert.Empty(t, sub.StripeCustomerID)
			assert.Empty(t, sub.StripeSubscriptionID)
			stored, err := s.AuthStore.GetWorkspace(t.Context(), w["id"].(string))
			require.NoError(t, err)
			assert.Empty(t, stored.StripeCustomerID)
			assert.Equal(t, string(sub.Plan), stored.Plan)
			// The end of the subscription arrives as an event, after the change.
			assert.Equal(t, http.StatusOK, s.deliver(t, sandboxHook, sandboxTestSecret, "evt_1", "customer.subscription.deleted", s.sandbox.Get(subscriptions[0]["id"].(string))))
			if !open {
				s.assertInTrial(t, w)
				return
			}
			assert.Equal(t, billing.PlanNone, s.subscription(t, w).Plan)
			// The paid periods of the two subscriptions start at different times.
			s.live.SetClock(func() time.Time { return time.Now().Add(time.Minute) })
			s.pay(t, w, s.live, teamForm)
			assert.Equal(t, billing.PlanTeam, s.subscription(t, w).Plan)
			code, got := s.put(t, w, true)
			assert.Equal(t, http.StatusConflict, code)
			assert.Contains(t, got["error"], "is a customer in the Stripe account that sells")
			assert.Equal(t, "active", s.live.All("subscriptions")[0]["status"])
		})
	}
}

// A plan that an administrator gave stays, in both directions.
func TestStripeSandbox_KeepsAGivenPlan(t *testing.T) {
	s := newTwoAccounts(t)
	w := s.onboard(t, s.admin, "bowrain-hq")
	setAdminPlan(t, s.signUps, s.admin, w, "enterprise")
	for _, sandbox := range []bool{true, true, false} {
		s.set(t, w, sandbox)
		sub := s.subscription(t, w)
		assert.Equal(t, billing.PlanEnterprise, sub.Plan)
		assert.Equal(t, "active", sub.Status)
		assert.Nil(t, sub.TrialEndsAt)
		s.assertPlan(t, w["id"].(string), billing.PlanEnterprise)
	}
}

func TestStripeSandbox_Rejected(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Config)
		why    string
	}{
		"no key":            {func(cfg *Config) { cfg.StripeSandbox.SecretKey = "" }, "the server has no key for the Stripe sandbox"},
		"no price":          {func(cfg *Config) { cfg.StripeSandbox.TeamPriceID = "" }, "the server has no Stripe price for Team"},
		"no webhook secret": {func(cfg *Config) { cfg.StripeSandbox.WebhookSecret = "" }, "the server has no webhook secret"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTwoAccounts(t, c.change)
			w := s.onboard(t, s.admin, "tests")
			code, got := s.put(t, w, true)
			assert.Equal(t, http.StatusConflict, code)
			assert.Contains(t, got["error"], c.why)
			assert.False(t, s.subscription(t, w).Sandbox)
			if name != "no price" {
				assert.Equal(t, http.StatusServiceUnavailable, s.deliver(t, sandboxHook, sandboxTestSecret, "evt_1", "invoice.paid", stripetest.Object{}))
			}
		})
	}
	s := newTwoAccounts(t)
	w := s.onboard(t, s.admin, "tests")
	path := "/api/admin/workspaces/" + w["id"].(string) + "/stripe-sandbox"
	code, _ := callWithToken(t, s.Server, s.admin, http.MethodPut, path, `{}`)
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = callWithToken(t, s.Server, s.admin, http.MethodPut, "/api/admin/workspaces/none/stripe-sandbox", `{"sandbox":true}`)
	assert.Equal(t, http.StatusNotFound, code)
}

// A purchase that began before the change of the account is not made in the former one.
func TestStripeSandbox_ChangedDuringAPurchase(t *testing.T) {
	s := newTwoAccounts(t)
	w := s.onboard(t, s.admin, "tests")
	former := s.sellingAccount()
	s.set(t, w, true)
	_, _, err := s.lockAccount(t.Context(), w["id"].(string), former)
	require.ErrorIs(t, err, errAccountChanged)
	_, unlock, err := s.lockAccount(t.Context(), w["id"].(string), s.sandboxAccount)
	require.NoError(t, err, "the lock was given back")
	unlock()
}
