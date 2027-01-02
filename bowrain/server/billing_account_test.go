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

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

const noAccount = `{"subscription":null,"card":null}`

// read decodes a successful response.
func read[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got T
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got), rec.Body.String())
	return got
}

// rejected checks the status and the body of a rejected request.
func (w *stripeWorkspace) rejected(t *testing.T, rec *httptest.ResponseRecorder, status int, contains string) {
	t.Helper()
	assert.Equal(t, status, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), contains)
}

func (w *stripeWorkspace) account(t *testing.T) billing.Account {
	t.Helper()
	return read[billing.Account](t, w.call(t, http.MethodGet, "account", ""))
}

func (w *stripeWorkspace) preview(t *testing.T, plan string) billing.PlanPreview {
	t.Helper()
	return read[billing.PlanPreview](t, w.call(t, http.MethodPost, "preview", `{"plan":"`+plan+`"}`))
}

func (w *stripeWorkspace) openForm(t *testing.T, body string) billing.PaymentForm {
	t.Helper()
	return read[billing.PaymentForm](t, w.call(t, http.MethodPost, "payments", body))
}

func (w *stripeWorkspace) finish(t *testing.T, id string) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, http.MethodPost, "payments/finish", `{"id":"`+id+`"}`)
}

// buy pays for Team in the payment form and returns the subscription. Half of its first
// period is over.
func (w *stripeWorkspace) buy(t *testing.T, card stripetest.CardResult) string {
	t.Helper()
	return w.buyPlan(t, "team", card)
}

// buyPlan is buy for a plan. The later payments have the result of the card.
func (w *stripeWorkspace) buyPlan(t *testing.T, plan string, card stripetest.CardResult) string {
	t.Helper()
	form := w.openForm(t, strings.ReplaceAll(teamForm, `"plan":"team"`, `"plan":"`+plan+`"`))
	w.stripe.SetClock(func() time.Time { return time.Now().AddDate(0, 0, -15) })
	require.True(t, w.stripe.Pay(form.ID, "visa", "4242", stripetest.CardWorks))
	w.stripe.SetClock(time.Now)
	outcome := read[billing.PaymentOutcome](t, w.finish(t, form.ID))
	require.Equal(t, billing.PaymentDone, outcome.Status)
	id, _ := w.stripe.Get(form.ID)["subscription"].(string)
	require.NotEmpty(t, id)
	w.stripe.Update(w.stripe.Get(id)["default_payment_method"].(string), stripetest.Object{"test_result": string(card)})
	return id
}

func (w *stripeWorkspace) invoices(t *testing.T) []billing.StripeInvoice {
	t.Helper()
	return read[struct {
		Invoices []billing.StripeInvoice `json:"invoices"`
	}](t, w.call(t, http.MethodGet, "invoices", "")).Invoices
}

// The first payment of a plan is made in the page. The workspace has the plan as
// soon as the page reports the payment, and the webhook event that follows
// changes nothing.
func TestBillingAccount_FirstPayment(t *testing.T) {
	w := newStripeWorkspace(t)
	assert.JSONEq(t, noAccount, w.call(t, http.MethodGet, "account", "").Body.String(), "a new workspace")

	preview := w.preview(t, "team")
	assert.WithinDuration(t, time.Now(), preview.StartsAt, time.Minute)
	assert.Equal(t, int64(4900), preview.DueNow)
	assert.Equal(t, int64(4900), preview.Amount)
	assert.Equal(t, int64(2_000_000), preview.CreditsNow)
	assert.Equal(t, int64(2_000_000), preview.MonthlyCredits)
	assert.Nil(t, preview.TrialEndsAt)
	assert.Equal(t, "usd", preview.Currency)

	form := w.openForm(t, `{"kind":"plan","plan":"team","start_now":true,"return_url":"https://app.test/billing?payment={CHECKOUT_SESSION_ID}",
		"look":{"background":"#0f1117","language":"en-US"}}`)
	assert.NotEmpty(t, form.ClientSecret)
	session := w.stripe.Get(form.ID)
	assert.Equal(t, "embedded_page", session["ui_mode"])
	assert.Equal(t, "if_required", session["redirect_on_completion"])
	assert.Equal(t, stripetest.Object{"enabled": true}, session["managed_payments"], "Stripe is the seller")
	assert.Equal(t, "https://app.test/billing?payment={CHECKOUT_SESSION_ID}", session["return_url"])
	assert.Equal(t, "en", session["locale"])
	assert.Equal(t, stripetest.Object{"background_color": "#0f1117"}, session["branding_settings"])
	assert.Nil(t, session["success_url"])
	w.rejected(t, w.finish(t, form.ID), http.StatusConflict, "not complete")

	require.True(t, w.stripe.Pay(form.ID, "visa", "4242", stripetest.CardWorks))
	assert.Equal(t, billing.PaymentOutcome{Status: billing.PaymentDone}, read[billing.PaymentOutcome](t, w.finish(t, form.ID)))

	stored := w.subscription(t)
	assert.Equal(t, billing.PlanTeam, stored.Plan)
	w.event(t, "evt_1", "checkout.session.completed", w.stripe.Get(form.ID))
	assert.Equal(t, stored.StripeSubscriptionID, w.subscription(t).StripeSubscriptionID)

	account := w.account(t)
	require.NotNil(t, account.Subscription)
	assert.Equal(t, billing.PlanTeam, account.Subscription.Plan)
	assert.Equal(t, "active", account.Subscription.Status)
	assert.Equal(t, int64(4900), account.Subscription.Amount)
	assert.Equal(t, "usd", account.Subscription.Currency)
	assert.Equal(t, &billing.NextPayment{At: account.Subscription.PeriodEnd, Amount: 4900}, account.Subscription.NextPayment)
	assert.Nil(t, account.Subscription.OpenInvoice)
	assert.Equal(t, &billing.PaymentCard{Brand: "visa", Last4: "4242", ExpMonth: 4, ExpYear: 2030}, account.Card)

	w.rejected(t, w.call(t, http.MethodPost, "payments", `{"kind":"plan","plan":"team","start_now":true,"return_url":"https://app.test/"}`),
		http.StatusConflict, "has a paid plan")
	w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"team"}`), http.StatusConflict, "has this plan")
	assert.Equal(t, int64(billing.TeamMonthlyCredits), w.credits(t))
}

// The webhook event alone applies a payment too, for an owner who closed the
// page.
func TestBillingAccount_FirstPaymentWithoutThePage(t *testing.T) {
	w := newStripeWorkspace(t)
	form := w.openForm(t, `{"kind":"plan","plan":"team","start_now":true,"return_url":"https://app.test/billing"}`)
	require.True(t, w.stripe.Pay(form.ID, "visa", "4242", stripetest.CardWorks))
	w.event(t, "evt_1", "checkout.session.completed", w.stripe.Get(form.ID))
	assert.Equal(t, billing.PlanTeam, w.subscription(t).Plan)
}

// credits returns the balance of the workspace, as a request of one of its members
// has it.
func (w *stripeWorkspace) credits(t *testing.T) int64 {
	t.Helper()
	_, err := billing.EnsureMonthlyAllocation(t.Context(), w.BillingStore, w.id, w.subscription(t).Plan)
	require.NoError(t, err)
	balance, err := w.BillingStore.CheckCredits(t.Context(), w.id)
	require.NoError(t, err)
	return balance
}

func TestBillingAccount_CancelAndKeep(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, stripetest.CardWorks)

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "cancel", ""))
	account := w.account(t)
	require.NotNil(t, account.Subscription.CancelAt)
	assert.True(t, account.Subscription.PeriodEnd.Equal(*account.Subscription.CancelAt))
	assert.Nil(t, account.Subscription.NextPayment)
	assert.Equal(t, billing.PlanTeam, w.subscription(t).Plan)
	assert.NotNil(t, w.subscription(t).CancelAt)

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "keep", ""))
	assert.Nil(t, w.account(t).Subscription.CancelAt)
	assert.Nil(t, w.subscription(t).CancelAt)
	assert.Equal(t, int64(4900), w.account(t).Subscription.NextPayment.Amount)

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "cancel", ""))
	w.stripe.Renew(sub, stripetest.CardWorks)
	w.event(t, "evt_end", "customer.subscription.deleted", w.stripe.Get(sub))
	assert.Equal(t, billing.PlanNone, w.subscription(t).Plan)
	assert.Nil(t, w.account(t).Subscription)
	w.rejected(t, w.call(t, http.MethodPost, "keep", ""), http.StatusConflict, "no paid plan")
	assert.NotEqual(t, sub, w.buy(t, stripetest.CardWorks), "the workspace buys a new subscription")
}

// A renewal that the bank wants confirmed waits for the owner. The account has the
// state, and paying the invoice opens the confirmation.
func TestBillingAccount_ARenewalNeedsAConfirmation(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, stripetest.CardWorks)
	w.stripe.Renew(sub, stripetest.CardConfirm)

	account := w.account(t)
	assert.Equal(t, "past_due", account.Subscription.Status)
	assert.Equal(t, &billing.OpenInvoice{Amount: 4900, Confirm: true}, account.Subscription.OpenInvoice)

	outcome := read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "pay", ""))
	assert.Equal(t, billing.PaymentConfirm, outcome.Status)
	w.stripe.Confirm(outcome.ClientSecret, false)
	assert.Equal(t, &billing.OpenInvoice{Amount: 4900}, w.account(t).Subscription.OpenInvoice, "the owner did not confirm")

	outcome = read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "pay", ""))
	w.stripe.Confirm(outcome.ClientSecret, true)
	account = w.account(t)
	assert.Equal(t, "active", account.Subscription.Status)
	assert.Nil(t, account.Subscription.OpenInvoice)
}

// After a failed payment the plan stays while Stripe tries again. A new card pays
// the open invoice.
func TestBillingAccount_FailedPayment(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, stripetest.CardWorks)
	w.stripe.Renew(sub, stripetest.CardDeclined)

	account := w.account(t)
	assert.Equal(t, "past_due", account.Subscription.Status)
	assert.Equal(t, &billing.OpenInvoice{Amount: 4900}, account.Subscription.OpenInvoice)
	assert.Nil(t, account.Subscription.NextPayment)
	assert.Equal(t, billing.PlanTeam, w.subscription(t).Plan)
	assert.Equal(t, "past_due", w.subscription(t).Status)
	assert.Equal(t, "open", w.invoices(t)[0].Status)
	w.rejected(t, w.call(t, http.MethodPost, "pay", ""), http.StatusPaymentRequired, "Your card was declined.")

	assert.Equal(t, billing.PaymentDone, w.newCard(t, "mastercard", "4444").Status)

	account = w.account(t)
	assert.Equal(t, "active", account.Subscription.Status)
	assert.Nil(t, account.Subscription.OpenInvoice)
	assert.Equal(t, "4444", account.Card.Last4)
	assert.Equal(t, "active", w.subscription(t).Status)
	assert.Equal(t, "paid", w.invoices(t)[0].Status)
}

// newCard changes the card of the workspace in the page.
func (w *stripeWorkspace) newCard(t *testing.T, brand, last4 string) billing.PaymentOutcome {
	t.Helper()
	return read[billing.PaymentOutcome](t, w.finish(t, w.enterCard(t, brand, last4, stripetest.CardWorks)))
}

// enterCard completes the form for a new card, which then has a result for each
// payment, and returns the form's id. The page has not reported it to the server.
func (w *stripeWorkspace) enterCard(t *testing.T, brand, last4 string, card stripetest.CardResult) string {
	t.Helper()
	form := w.openForm(t, `{"kind":"card","return_url":"https://app.test/billing"}`)
	require.True(t, w.stripe.Pay(form.ID, brand, last4, stripetest.CardWorks))
	intent := w.stripe.Get(w.stripe.Get(form.ID)["setup_intent"].(string))
	w.stripe.Update(intent["payment_method"].(string), stripetest.Object{"test_result": string(card)})
	return form.ID
}

// changes returns what the requests changed in Stripe since a request.
func (w *stripeWorkspace) changesSince(n int) []string {
	var paths []string
	for _, r := range w.stripe.Requests()[n:] {
		paths = append(paths, r.Path)
	}
	return paths
}

// A new card pays from then on. Stripe charges the card of the subscription until the
// customer no longer has it, so that card is detached after the new one is the
// customer's default.
func TestBillingAccount_NewCard(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, stripetest.CardWorks)
	customer := w.subscription(t).StripeCustomerID
	first := w.stripe.Get(sub)["default_payment_method"].(string)

	form := w.openForm(t, `{"kind":"card","return_url":"https://app.test/billing"}`)
	session := w.stripe.Get(form.ID)
	assert.Equal(t, "setup", session["mode"])
	assert.Equal(t, "elements", session["ui_mode"], "the page has the fields in its own colors")
	assert.Equal(t, form.ID+"_secret_test", form.ClientSecret)
	assert.Equal(t, "https://app.test/billing", session["return_url"])
	assert.Nil(t, session["managed_payments"], "Stripe has no seller for a form without a payment")
	w.rejected(t, w.finish(t, form.ID), http.StatusConflict, "not complete")
	assert.Equal(t, "4242", w.account(t).Card.Last4, "a form that is closed halfway changes nothing")
	assert.Equal(t, customer, w.stripe.Get(first)["customer"])

	require.True(t, w.stripe.Pay(form.ID, "mastercard", "8431", stripetest.CardWorks))
	before := len(w.stripe.Requests())
	assert.Equal(t, billing.PaymentDone, read[billing.PaymentOutcome](t, w.finish(t, form.ID)).Status)
	assert.Equal(t, []string{"/v1/customers/" + customer, "/v1/payment_methods/" + first + "/detach"}, w.changesSince(before))
	assert.Equal(t, "8431", w.account(t).Card.Last4)

	before = len(w.stripe.Requests())
	w.event(t, "evt_card", "checkout.session.completed", w.stripe.Get(form.ID))
	w.event(t, "evt_card_again", "checkout.session.completed", w.stripe.Get(form.ID))
	assert.Empty(t, w.changesSince(before), "the event of the form changes nothing after the page")

	w.stripe.Renew(sub, stripetest.CardWorks)
	assert.Equal(t, "paid", w.invoices(t)[0].Status)
	assert.Equal(t, "8431", w.account(t).Card.Last4)

	w.newCard(t, "visa", "1881")
	assert.Equal(t, "1881", w.account(t).Card.Last4)
	w.event(t, "evt_late", "checkout.session.completed", w.stripe.Get(form.ID))
	assert.Equal(t, "1881", w.account(t).Card.Last4, "a late event for an earlier card changes nothing")
}

// A card that the bank declines, or whose confirmation the owner cancels, leaves the form
// open and the old card in use. The same form then takes the next card.
func TestBillingAccount_NewCardThatTheBankRefuses(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, stripetest.CardWorks)
	form := w.openForm(t, `{"kind":"card","return_url":"https://app.test/billing"}`)
	stays := func(why string) {
		t.Helper()
		before := len(w.stripe.Requests())
		w.rejected(t, w.finish(t, form.ID), http.StatusConflict, "not complete")
		assert.Empty(t, w.changesSince(before), why)
		assert.Equal(t, "4242", w.account(t).Card.Last4, why)
	}

	require.False(t, w.stripe.Pay(form.ID, "visa", "0002", stripetest.CardDeclined))
	stays("a declined card")

	require.False(t, w.stripe.Pay(form.ID, "visa", "3184", stripetest.CardConfirm))
	stays("a card that waits for its bank")
	intent := w.stripe.Get(w.stripe.Get(form.ID)["setup_intent"].(string))
	w.stripe.Confirm(intent["client_secret"].(string), false)
	stays("a confirmation that the owner cancelled")

	require.False(t, w.stripe.Pay(form.ID, "visa", "3184", stripetest.CardConfirm))
	intent = w.stripe.Get(w.stripe.Get(form.ID)["setup_intent"].(string))
	w.stripe.Confirm(intent["client_secret"].(string), true)
	assert.Equal(t, billing.PaymentDone, read[billing.PaymentOutcome](t, w.finish(t, form.ID)).Status)
	assert.Equal(t, "3184", w.account(t).Card.Last4)
}

// The webhook event stores the new card when the owner closes the page after the
// form.
func TestBillingAccount_NewCardWithoutThePage(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, stripetest.CardWorks)
	id := w.enterCard(t, "mastercard", "8431", stripetest.CardWorks)
	assert.Equal(t, "4242", w.account(t).Card.Last4)
	w.event(t, "evt_card", "checkout.session.completed", w.stripe.Get(id))
	assert.Equal(t, "8431", w.account(t).Card.Last4)
}

// The change of the card can stop between its two steps. The new card is then the
// customer's default, the old one still pays and is shown, and the event completes
// the change.
func TestBillingAccount_NewCardStopsHalfway(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, stripetest.CardWorks)
	detach := "POST /v1/payment_methods/" + w.stripe.Get(sub)["default_payment_method"].(string) + "/detach"
	id := w.enterCard(t, "mastercard", "8431", stripetest.CardWorks)

	w.stripe.Fail(detach, stripetest.Failure{Status: http.StatusBadGateway, Type: "api_error", Message: "try again"})
	assert.Equal(t, http.StatusInternalServerError, w.finish(t, id).Code)
	assert.Equal(t, "4242", w.account(t).Card.Last4, "the card that Stripe charges")

	w.stripe.Fail(detach, stripetest.Failure{})
	w.event(t, "evt_card", "checkout.session.completed", w.stripe.Get(id))
	assert.Equal(t, "8431", w.account(t).Card.Last4)
}

// The new card is stored also when its bank declines the open invoice, and the
// event for it is processed.
func TestBillingAccount_NewCardThatIsDeclined(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, stripetest.CardWorks)
	w.stripe.Renew(sub, stripetest.CardDeclined)

	id := w.enterCard(t, "mastercard", "0341", stripetest.CardDeclined)
	w.event(t, "evt_card", "checkout.session.completed", w.stripe.Get(id))
	assert.Equal(t, "0341", w.account(t).Card.Last4)
	w.rejected(t, w.finish(t, id), http.StatusPaymentRequired, "card_declined")
	assert.NotNil(t, w.account(t).Subscription.OpenInvoice)

	assert.Equal(t, billing.PaymentDone, w.newCard(t, "visa", "1881").Status)
	assert.Equal(t, "active", w.account(t).Subscription.Status)
	assert.Nil(t, w.account(t).Subscription.OpenInvoice)
}

// A plan that is bought after the end of another one is paid with the card of its
// own payment, also when the customer has a default card from before.
func TestBillingAccount_CardOfTheNextPlan(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, stripetest.CardWorks)
	w.newCard(t, "mastercard", "8431")
	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "cancel", ""))
	w.stripe.Renew(sub, stripetest.CardWorks)
	w.event(t, "evt_end", "customer.subscription.deleted", w.stripe.Get(sub))

	w.buy(t, stripetest.CardWorks)
	assert.Equal(t, "4242", w.account(t).Card.Last4)
	w.newCard(t, "visa", "1881")
	assert.Equal(t, "1881", w.account(t).Card.Last4)
}

// The amounts have the VAT for the address in the payment form, and the price per
// month is without it.
func TestBillingAccount_VAT(t *testing.T) {
	w := newStripeWorkspace(t)
	w.stripe.SetVAT(25)
	w.buy(t, stripetest.CardWorks)

	account := w.account(t)
	assert.Equal(t, int64(4900), account.Subscription.Amount)
	assert.Equal(t, int64(6125), account.Subscription.NextPayment.Amount)
	assert.Equal(t, int64(6125), w.invoices(t)[0].Total)
	assert.Contains(t, w.invoices(t)[0].HostedURL, "invoice.stripe.com")
}

// The credits of a pack are added once, by the page or by the webhook event.
func TestBillingAccount_CreditPack(t *testing.T) {
	w := newStripeWorkspace(t)
	form := w.openForm(t, `{"kind":"credit_pack","start_now":true,"return_url":"https://app.test/billing"}`)
	require.True(t, w.stripe.Pay(form.ID, "visa", "4242", stripetest.CardWorks))

	read[billing.PaymentOutcome](t, w.finish(t, form.ID))
	read[billing.PaymentOutcome](t, w.finish(t, form.ID))
	w.event(t, "evt_1", "checkout.session.completed", w.stripe.Get(form.ID))

	credits, err := w.BillingStore.CheckCredits(t.Context(), w.id)
	require.NoError(t, err)
	assert.Equal(t, int64(billing.CreditPackCredits), credits)
}

// A payment form belongs to the workspace that opened it.
func TestBillingAccount_FinishTheFormOfAnotherWorkspace(t *testing.T) {
	w := newStripeWorkspace(t)
	form := w.openForm(t, `{"kind":"credit_pack","start_now":true,"return_url":"https://app.test/billing"}`)
	w.stripe.Update(form.ID, stripetest.Object{"metadata": stripetest.Object{"workspace_id": "another", "type": "credit_pack"}, "status": "complete", "payment_status": "paid"})

	w.rejected(t, w.finish(t, form.ID), http.StatusNotFound, "payment not found")
	w.rejected(t, w.finish(t, "cs_unknown"), http.StatusNotFound, "payment not found")
	w.rejected(t, w.finish(t, ""), http.StatusBadRequest, "id is required")
}

func TestBillingAccount_RejectedRequests(t *testing.T) {
	w := newStripeWorkspace(t)
	for _, plan := range []string{"", "free", "starter", "enterprise"} {
		w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"`+plan+`"}`), http.StatusBadRequest, "unknown plan")
	}
	for _, route := range []string{"cancel", "keep", "pay"} {
		w.rejected(t, w.call(t, http.MethodPost, route, ""), http.StatusConflict, "no paid plan")
	}
	w.rejected(t, w.call(t, http.MethodPost, "payments", `{"kind":"gift","return_url":"https://app.test/"}`), http.StatusBadRequest, "unknown kind")
	w.rejected(t, w.call(t, http.MethodPost, "payments", `{"kind":"card","return_url":"https://app.test/"}`), http.StatusConflict, "no paid plan")
	w.rejected(t, w.call(t, http.MethodPost, "payments", `{"kind":"plan","plan":"team"}`), http.StatusBadRequest, "return_url")
	w.rejected(t, w.call(t, http.MethodPost, "payments", `{"kind":"card"}`), http.StatusBadRequest, "return_url")
	w.stripe.Update("price_team", stripetest.Object{"active": false})
	w.useStripe()
	for path, body := range map[string]string{"preview": `{"plan":"team"}`, "payments": teamForm} {
		w.rejected(t, w.call(t, http.MethodPost, path, body), http.StatusServiceUnavailable, "not purchasable")
	}
}

// The page applies a payment on a server without a webhook secret too, and such
// a server rejects every event.
func TestBillingAccount_WithoutAWebhookSecret(t *testing.T) {
	w := newStripeWorkspace(t)
	handler := billing.NewWebhookHandler(w.BillingStore, "")
	handler.SetSubscriptionReader(w.StripeClient)
	w.WebhookHandler = handler

	w.buy(t, stripetest.CardWorks)
	assert.Equal(t, billing.PlanTeam, w.subscription(t).Plan)

	payload, signature := stripetest.Event("", "evt_1", "checkout.session.completed", stripetest.Object{})
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", strings.NewReader(string(payload)))
	req.Header.Set("Stripe-Signature", signature)
	rec := httptest.NewRecorder()
	w.GetEcho().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Error(t, handler.HandleWebhook(payload, signature))
}

type listedPlans struct {
	Plans      []billing.PlanInfo `json:"plans"`
	CreditPack struct {
		Purchasable bool           `json:"purchasable"`
		Price       *billing.Price `json:"price"`
	} `json:"credit_pack"`
	PublishableKey string `json:"publishable_key"`
}

// The plans have their prices from Stripe. Without a response from Stripe they can
// still be bought.
func TestBillingAccount_PlansHaveTheirPrices(t *testing.T) {
	w := newStripeWorkspace(t)
	w.stripe.Update("price_pro", stripetest.Object{"active": false})

	got := read[listedPlans](t, w.call(t, http.MethodGet, "plans", ""))

	prices, sold := map[billing.Plan]*billing.Price{}, map[billing.Plan]bool{}
	for _, p := range got.Plans {
		prices[p.ID], sold[p.ID] = p.Price, p.Purchasable
	}
	assert.Equal(t, map[billing.Plan]*billing.Price{
		billing.PlanPro: nil, billing.PlanTeam: {Amount: 4900, Currency: "usd"}, billing.PlanEnterprise: nil,
	}, prices)
	assert.Equal(t, map[billing.Plan]bool{billing.PlanPro: false, billing.PlanTeam: true, billing.PlanEnterprise: false}, sold)
	assert.Equal(t, int64(1500), got.CreditPack.Price.Amount)
	assert.True(t, got.CreditPack.Purchasable)
	assert.Equal(t, "pk_test_1", got.PublishableKey)

	w.stripe.Fail("GET /v1/prices", stripetest.Failure{Status: http.StatusBadGateway, Type: "api_error", Message: "down"})
	assert.Equal(t, got, read[listedPlans](t, w.call(t, http.MethodGet, "plans", "")), "the prices are kept for some minutes")
	w.useStripe()
	got = read[listedPlans](t, w.call(t, http.MethodGet, "plans", ""))
	for _, p := range got.Plans {
		assert.Nil(t, p.Price, p.ID)
		assert.Equal(t, p.ID != billing.PlanEnterprise, p.Purchasable, p.ID)
	}
	assert.Nil(t, got.CreditPack.Price)
	assert.True(t, got.CreditPack.Purchasable)
	assert.Equal(t, http.StatusInternalServerError, w.call(t, http.MethodPost, "payments", teamForm).Code, "a purchase needs the price")
}
