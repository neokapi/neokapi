package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

const noAccount = `{"subscription":null,"card":null,"editors":1}`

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

func (w *stripeWorkspace) preview(t *testing.T, plan string, seats int) billing.ChangePreview {
	t.Helper()
	return read[billing.ChangePreview](t, w.call(t, http.MethodPost, "preview", fmt.Sprintf(`{"plan":%q,"seats":%d}`, plan, seats)))
}

// change confirms a preview.
func (w *stripeWorkspace) change(t *testing.T, p billing.ChangePreview) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, http.MethodPost, "change", fmt.Sprintf(`{"plan":%q,"seats":%d,"proration_date":%d,"due_now":%d,"start_now":true}`, p.Plan, p.Seats, p.ProrationDate, p.DueNow))
}

func (w *stripeWorkspace) openForm(t *testing.T, body string) billing.PaymentForm {
	t.Helper()
	return read[billing.PaymentForm](t, w.call(t, http.MethodPost, "payments", body))
}

func (w *stripeWorkspace) finish(t *testing.T, id string) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, http.MethodPost, "payments/finish", `{"id":"`+id+`"}`)
}

// buy pays for a plan in the payment form and returns the subscription. Half of
// its first period is over.
func (w *stripeWorkspace) buy(t *testing.T, plan string, seats int, card stripetest.CardResult) string {
	t.Helper()
	form := w.openForm(t, fmt.Sprintf(`{"kind":"plan","plan":%q,"seats":%d,"start_now":true,"return_url":"https://app.test/billing"}`, plan, seats))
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

// halfPeriod moves the period of a subscription, so that half of it is over.
func (w *stripeWorkspace) halfPeriod(id string) {
	w.startPeriod(id, time.Now().AddDate(0, 0, -15))
}

// startPeriod moves the period of a subscription to a month from start.
func (w *stripeWorkspace) startPeriod(id string, start time.Time) {
	items := w.stripe.Get(id)["items"].(stripetest.Object)
	item := items["data"].([]any)[0].(stripetest.Object)
	item["current_period_start"], item["current_period_end"] = start.Unix(), start.AddDate(0, 1, 0).Unix()
	w.stripe.Update(id, stripetest.Object{"items": items})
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
	assert.JSONEq(t, noAccount, w.call(t, http.MethodGet, "account", "").Body.String(), "the owner is the only editor of a new workspace")

	preview := w.preview(t, "team", 2)
	assert.True(t, preview.AtOnce)
	assert.Equal(t, int64(4000), preview.DueNow)
	assert.Equal(t, int64(4000), preview.Amount)
	assert.Equal(t, int64(6_000_000), preview.CreditsNow)
	assert.Equal(t, int64(6_000_000), preview.MonthlyCredits)
	assert.Equal(t, "usd", preview.Currency)

	form := w.openForm(t, `{"kind":"plan","plan":"team","seats":2,"start_now":true,"return_url":"https://app.test/billing?payment={CHECKOUT_SESSION_ID}",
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
	assert.Equal(t, 2, stored.SeatCount)
	w.event(t, "evt_1", "checkout.session.completed", w.stripe.Get(form.ID))
	assert.Equal(t, stored.StripeSubscriptionID, w.subscription(t).StripeSubscriptionID)

	account := w.account(t)
	require.NotNil(t, account.Subscription)
	assert.Equal(t, billing.PlanTeam, account.Subscription.Plan)
	assert.Equal(t, "active", account.Subscription.Status)
	assert.Equal(t, 2, account.Subscription.Seats)
	assert.Equal(t, int64(4000), account.Subscription.Amount)
	assert.Equal(t, "usd", account.Subscription.Currency)
	assert.Equal(t, &billing.NextPayment{At: account.Subscription.PeriodEnd, Amount: 4000}, account.Subscription.NextPayment)
	assert.Nil(t, account.Subscription.Scheduled)
	assert.Nil(t, account.Subscription.OpenInvoice)
	assert.Equal(t, &billing.PaymentCard{Brand: "visa", Last4: "4242", ExpMonth: 4, ExpYear: 2030}, account.Card)

	w.rejected(t, w.call(t, http.MethodPost, "payments", `{"kind":"plan","plan":"team","start_now":true,"return_url":"https://app.test/"}`),
		http.StatusConflict, "has a paid plan")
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

// More seats cost the part of the period that is left, at once, and exactly what
// the preview showed. Their credits come with the payment, in the same proportion.
func TestBillingAccount_MoreSeats(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 2, stripetest.CardWorks)

	preview := w.preview(t, "team", 4)
	assert.True(t, preview.AtOnce)
	assert.Equal(t, int64(8000), preview.Amount)
	assert.InDelta(t, 2000, preview.DueNow, 200, "half of the period for two seats")
	assert.Zero(t, preview.Credit)
	assert.InDelta(t, 3_000_000, preview.CreditsNow, 300_000, "half of the month for two seats")
	assert.Equal(t, int64(12_000_000), preview.MonthlyCredits)
	assert.Equal(t, 2, w.account(t).Subscription.Seats, "a preview changes nothing")
	require.Equal(t, int64(6_000_000), w.credits(t))

	assert.Equal(t, billing.PaymentDone, read[billing.PaymentOutcome](t, w.change(t, preview)).Status)

	assert.Equal(t, 4, w.subscription(t).SeatCount)
	assert.Equal(t, 4, w.account(t).Subscription.Seats)
	assert.Equal(t, preview.DueNow, w.invoices(t)[0].Total)
	assert.Equal(t, "paid", w.invoices(t)[0].Status)
	update := lastRequest(t, w.stripe, "/v1/subscriptions/"+sub)
	assert.Equal(t, "pending_if_incomplete", update["payment_behavior"])
	assert.Equal(t, "always_invoice", update["proration_behavior"])
	assert.Equal(t, preview.ProrationDate, update["proration_date"])

	assert.Equal(t, 6_000_000+preview.CreditsNow, w.credits(t))
	invoice := w.stripe.Get(w.stripe.Get(sub)["latest_invoice"].(string))
	w.event(t, "evt_1", "customer.subscription.updated", w.stripe.Get(sub))
	w.event(t, "evt_2", "invoice.paid", invoice)
	w.event(t, "evt_3", "invoice.paid", invoice)
	assert.Equal(t, 6_000_000+preview.CreditsNow, w.credits(t), "the events of Stripe add nothing more")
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

func lastRequest(t *testing.T, account *stripetest.Server, path string) stripetest.Object {
	t.Helper()
	requests := account.Requests()
	for _, request := range slices.Backward(requests) {
		if request.Path == path {
			return request.Form
		}
	}
	t.Fatalf("no request to %s", path)
	return nil
}

// A change is made for the amount the owner confirmed, and for no other one.
func TestBillingAccount_OutdatedPreview(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, "team", 2, stripetest.CardWorks)
	preview := w.preview(t, "team", 3)

	for name, edit := range map[string]func(*billing.ChangePreview){
		"another amount": func(p *billing.ChangePreview) { p.DueNow-- },
		"an old time":    func(p *billing.ChangePreview) { p.ProrationDate -= 3600 },
		"a later time":   func(p *billing.ChangePreview) { p.ProrationDate += 86400 },
		"no preview":     func(p *billing.ChangePreview) { p.ProrationDate, p.DueNow = 0, 0 },
	} {
		outdated := preview
		edit(&outdated)
		w.rejected(t, w.change(t, outdated), http.StatusConflict, `"error":"preview_outdated"`)
		assert.Equal(t, 2, w.account(t).Subscription.Seats, name)
	}
	assert.Len(t, w.invoices(t), 1)
}

// The paid period can end between the preview and the confirmation. The amounts
// are then for a period that is over, and the owner gets a new preview.
func TestBillingAccount_PreviewFromThePeriodBefore(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 2, stripetest.CardWorks)
	preview := w.preview(t, "team", 3)
	w.startPeriod(sub, time.Now().Add(time.Minute))

	w.rejected(t, w.change(t, preview), http.StatusConflict, `"error":"preview_outdated"`)

	assert.Equal(t, 2, w.account(t).Subscription.Seats)
	assert.Len(t, w.invoices(t), 1)
}

// Two confirmations of the same change, such as a double click, are paid once.
func TestBillingAccount_TheSameChangeTwice(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, "team", 2, stripetest.CardWorks)
	preview := w.preview(t, "team", 3)

	recs := make([]*httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	body := fmt.Sprintf(`{"plan":"team","seats":3,"proration_date":%d,"due_now":%d,"start_now":true}`, preview.ProrationDate, preview.DueNow)
	for i := range recs {
		wg.Go(func() {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/"+w.slug+"/billing/change", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+w.token)
			recs[i] = httptest.NewRecorder()
			w.GetEcho().ServeHTTP(recs[i], req)
		})
	}
	wg.Wait()

	for _, rec := range recs {
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	assert.Len(t, w.invoices(t), 2, "the first payment and one change")
}

// After a declined payment the plan is as it was, and nothing is left to pay.
func TestBillingAccount_DeclinedChange(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 1, stripetest.CardDeclined)
	before := w.credits(t)

	w.rejected(t, w.change(t, w.preview(t, "team", 3)), http.StatusPaymentRequired, `"error":"card_declined"`)

	assert.Equal(t, 1, w.subscription(t).SeatCount)
	assert.Equal(t, before, w.credits(t))
	account := w.account(t)
	assert.Equal(t, 1, account.Subscription.Seats)
	assert.Nil(t, account.Subscription.Waiting)
	assert.Nil(t, account.Subscription.OpenInvoice)
	assert.Nil(t, w.stripe.Get(sub)["pending_update"])
	assert.Len(t, w.invoices(t), 1, "the void invoice of the change is not listed")
}

// Stripe can have a card of which it returns no details. A declined payment is
// then still a declined card, and a subscription without any card has a message of
// its own.
func TestBillingAccount_DeclinedChangeWithACardOnlyStripeHas(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 1, stripetest.CardWorks)
	customer := w.stripe.Get(sub)["customer"].(string)
	w.stripe.Update(sub, stripetest.Object{"default_payment_method": nil})
	w.stripe.Update(customer, stripetest.Object{"invoice_settings": nil})
	require.Nil(t, w.account(t).Card)
	more := w.preview(t, "team", 3)

	w.rejected(t, w.change(t, more), http.StatusConflict, "the workspace has no card")

	w.stripe.Fail("POST /v1/subscriptions/"+sub, stripetest.Failure{
		Status: http.StatusPaymentRequired, Type: "card_error", Code: "card_declined", Message: "Your card was declined.",
	})
	w.rejected(t, w.change(t, more), http.StatusPaymentRequired, `"error":"card_declined"`)
}

// A change waits while the bank of the card asks for a confirmation.
func TestBillingAccount_ConfirmationOfTheBank(t *testing.T) {
	start := func(t *testing.T) (*stripeWorkspace, billing.PaymentOutcome) {
		t.Helper()
		w := newStripeWorkspace(t)
		w.buy(t, "team", 2, stripetest.CardConfirm)
		outcome := read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 3)))
		assert.Equal(t, billing.PaymentConfirm, outcome.Status)
		assert.NotEmpty(t, outcome.ClientSecret)
		account := w.account(t)
		assert.Equal(t, 2, account.Subscription.Seats)
		require.NotNil(t, account.Subscription.Waiting)
		assert.Equal(t, 3, account.Subscription.Waiting.Seats)
		assert.Equal(t, billing.PlanTeam, account.Subscription.Waiting.Plan)
		assert.Equal(t, int64(6000), account.Subscription.Waiting.Amount)
		assert.Nil(t, account.Subscription.OpenInvoice)
		return w, outcome
	}
	t.Run("confirmed", func(t *testing.T) {
		w, outcome := start(t)
		w.stripe.Confirm(outcome.ClientSecret, true)
		account := w.account(t)
		assert.Nil(t, account.Subscription.Waiting)
		assert.Equal(t, 3, account.Subscription.Seats)
		assert.Equal(t, 3, w.subscription(t).SeatCount, "reading the account updates the workspace")
	})
	t.Run("refused and undone", func(t *testing.T) {
		w, outcome := start(t)
		w.stripe.Confirm(outcome.ClientSecret, false)
		w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"team","seats":4}`), http.StatusConflict, "waits for its payment")
		read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "keep", ""))
		account := w.account(t)
		assert.Nil(t, account.Subscription.Waiting)
		assert.Equal(t, 2, account.Subscription.Seats)
	})
	t.Run("paid later", func(t *testing.T) {
		w, outcome := start(t)
		again := read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "pay", ""))
		assert.Equal(t, outcome, again, "the same payment is confirmed")
	})
}

// Fewer seats start at the end of the paid period, and can be undone until then.
func TestBillingAccount_Decrease(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 3, stripetest.CardWorks)
	end := w.account(t).Subscription.PeriodEnd

	preview := w.preview(t, "team", 2)
	assert.False(t, preview.AtOnce)
	assert.True(t, end.Equal(preview.StartsAt))
	assert.Zero(t, preview.DueNow)
	assert.Zero(t, preview.CreditsNow)
	assert.Equal(t, int64(4000), preview.Amount)
	assert.Equal(t, int64(6_000_000), preview.MonthlyCredits)
	read[billing.PaymentOutcome](t, w.change(t, preview))

	account := w.account(t)
	assert.Equal(t, 3, account.Subscription.Seats)
	require.NotNil(t, account.Subscription.Scheduled)
	assert.Equal(t, billing.PlanTeam, account.Subscription.Scheduled.Plan)
	assert.Equal(t, 2, account.Subscription.Scheduled.Seats)
	assert.Equal(t, int64(4000), account.Subscription.Scheduled.Amount)
	assert.True(t, end.Equal(account.Subscription.Scheduled.At))
	assert.Equal(t, int64(4000), account.Subscription.NextPayment.Amount)
	assert.Equal(t, 3, w.subscription(t).SeatCount)
	w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"team","seats":4}`), http.StatusConflict, "another change is planned")

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "keep", ""))
	assert.Nil(t, w.account(t).Subscription.Scheduled)
	assert.Equal(t, int64(6000), w.account(t).Subscription.NextPayment.Amount)

	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 2)))
	w.stripe.Renew(sub, stripetest.CardWorks)
	w.event(t, "evt_renewal", "customer.subscription.updated", w.stripe.Get(sub))
	assert.Equal(t, 2, w.subscription(t).SeatCount)
	assert.Nil(t, w.account(t).Subscription.Scheduled, "the change has started")
	assert.Equal(t, int64(4000), w.invoices(t)[0].Total)

	// The schedule of the change is still there, and another change is possible.
	w.halfPeriod(sub)
	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 5)))
	assert.Equal(t, 5, w.account(t).Subscription.Seats)
}

// Each editor takes a seat, so the owner cannot buy fewer seats than the workspace
// has editors, nor go below them later.
func TestBillingAccount_SeatsForEachEditor(t *testing.T) {
	w := newStripeWorkspace(t)
	for _, name := range []string{"ada", "tove"} {
		u := &platauth.User{Email: name + "@fernwell.test", Name: name}
		require.NoError(t, w.AuthStore.CreateUser(t.Context(), u))
		require.NoError(t, w.AuthStore.AddMember(t.Context(), w.id, u.ID, platauth.RoleAdmin))
	}
	const refused = "the workspace has 3 editors, so it needs at least 3 seats"
	two := `{"kind":"plan","plan":"team","seats":2,"start_now":true,"return_url":"https://app.test/billing"}`
	w.rejected(t, w.call(t, http.MethodPost, "payments", two), http.StatusBadRequest, refused)
	w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"team","seats":2}`), http.StatusBadRequest, refused)

	w.buy(t, "team", 5, stripetest.CardWorks)
	sent := len(w.stripe.Requests())
	for _, route := range []string{"preview", "change"} {
		w.rejected(t, w.call(t, http.MethodPost, route, `{"plan":"team","seats":2}`), http.StatusBadRequest, refused)
	}
	assert.Empty(t, w.changesSince(sent), "Stripe gets no request")

	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 3)))
	assert.Equal(t, 3, w.account(t).Subscription.Scheduled.Seats)
}

// editor adds a person to the workspace as an administrator.
func (w *stripeWorkspace) editor(t *testing.T, name string) *httptest.ResponseRecorder {
	t.Helper()
	u := &platauth.User{Email: name + "@fernwell.test", Name: name}
	require.NoError(t, w.AuthStore.CreateUser(t.Context(), u))
	return membersRequest(t, w.Server, http.MethodPost, "/api/v1/"+w.slug+"/members", w.token, map[string]any{"user_id": u.ID, "role": "admin"})
}

// Fewer seats start at the end of the paid period. From the moment the owner
// chooses them, a new editor needs a seat in the smaller number.
func TestBillingAccount_PlannedSeatsCountForNewEditors(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 4, stripetest.CardWorks)
	require.Equal(t, http.StatusCreated, w.editor(t, "ada").Code)

	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 2)))
	assert.Equal(t, 4, w.subscription(t).SeatCount)
	assert.Equal(t, 2, w.subscription(t).PlannedSeats)
	w.rejected(t, w.editor(t, "tove"), http.StatusForbidden, codeEditorSeatsPlanned)

	// Stripe refuses another change, and the planned one stays.
	w.rejected(t, w.call(t, http.MethodPost, "change", `{"plan":"team","seats":3,"start_now":true}`), http.StatusConflict, "another change is planned")
	assert.Equal(t, 2, w.subscription(t).PlannedSeats)

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "keep", ""))
	assert.Zero(t, w.subscription(t).PlannedSeats)
	require.Equal(t, http.StatusCreated, w.editor(t, "jonas").Code)

	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 3)))
	require.Equal(t, 3, w.subscription(t).PlannedSeats)
	w.stripe.Renew(sub, stripetest.CardWorks)
	w.event(t, "evt_renewal", "customer.subscription.updated", w.stripe.Get(sub))
	assert.Equal(t, 3, w.subscription(t).SeatCount)
	assert.Zero(t, w.subscription(t).PlannedSeats, "the change has started")
}

// A change that Stripe does not make leaves no planned number of seats.
func TestBillingAccount_PlannedSeatsAfterARefusedChange(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, "team", 4, stripetest.CardWorks)
	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "cancel", ""))
	w.rejected(t, w.call(t, http.MethodPost, "change", `{"plan":"team","seats":2,"start_now":true}`), http.StatusConflict, "is cancelled")
	assert.Zero(t, w.subscription(t).PlannedSeats)
}

// The page updates a record without the planned number, such as one from before
// the server stored it.
func TestBillingAccount_StoresAPlannedChangeOfStripe(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, "team", 4, stripetest.CardWorks)
	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 2)))
	require.NoError(t, w.BillingStore.SetPlannedSeats(t.Context(), w.id, 0))
	w.account(t)
	assert.Equal(t, 2, w.subscription(t).PlannedSeats)
}

// Fewer seats and a new editor at the same time: one of the two is refused.
func TestBillingAccount_FewerSeatsAndANewEditorAtOnce(t *testing.T) {
	for range 5 {
		w := newStripeWorkspace(t)
		w.buy(t, "team", 2, stripetest.CardWorks)
		var fewer, editor *httptest.ResponseRecorder
		var wg sync.WaitGroup
		wg.Go(func() { fewer = w.call(t, http.MethodPost, "change", `{"plan":"team","seats":1}`) })
		wg.Go(func() { editor = w.editor(t, "ada") })
		wg.Wait()

		editors, err := w.editorsOf(t.Context(), w.id)
		require.NoError(t, err)
		seats := w.subscription(t)
		if editor.Code == http.StatusCreated {
			assert.Zero(t, seats.PlannedSeats, fewer.Body.String())
			assert.Len(t, editors, 2)
		} else {
			assert.Equal(t, 1, seats.PlannedSeats, editor.Body.String())
			assert.Equal(t, http.StatusOK, fewer.Code, fewer.Body.String())
			assert.Len(t, editors, 1)
		}
	}
}

func TestBillingAccount_CancelAndKeep(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 3, stripetest.CardWorks)
	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 2)))

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "cancel", ""))
	account := w.account(t)
	require.NotNil(t, account.Subscription.CancelAt)
	assert.True(t, account.Subscription.PeriodEnd.Equal(*account.Subscription.CancelAt))
	assert.Nil(t, account.Subscription.NextPayment)
	assert.Nil(t, account.Subscription.Scheduled, "a planned change ends with the plan")
	assert.Zero(t, w.subscription(t).PlannedSeats)
	assert.Equal(t, billing.PlanTeam, w.subscription(t).Plan)
	assert.NotNil(t, w.subscription(t).CancelAt)
	w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"team","seats":4}`), http.StatusConflict, "is cancelled")

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "keep", ""))
	assert.Nil(t, w.account(t).Subscription.CancelAt)
	assert.Nil(t, w.subscription(t).CancelAt)

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "cancel", ""))
	w.stripe.Renew(sub, stripetest.CardWorks)
	w.event(t, "evt_end", "customer.subscription.deleted", w.stripe.Get(sub))
	assert.Equal(t, billing.PlanNone, w.subscription(t).Plan)
	assert.Nil(t, w.account(t).Subscription)
	w.rejected(t, w.call(t, http.MethodPost, "keep", ""), http.StatusConflict, "no paid plan")
	assert.NotEqual(t, sub, w.buy(t, "team", 1, stripetest.CardWorks), "the workspace buys a new subscription")
}

// A renewal that the bank wants confirmed waits for the owner. The account has the
// state, and paying the invoice opens the confirmation.
func TestBillingAccount_ARenewalNeedsAConfirmation(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 1, stripetest.CardWorks)
	w.stripe.Renew(sub, stripetest.CardConfirm)

	account := w.account(t)
	assert.Equal(t, "past_due", account.Subscription.Status)
	assert.Equal(t, &billing.OpenInvoice{Amount: 2000, Confirm: true}, account.Subscription.OpenInvoice)

	outcome := read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "pay", ""))
	assert.Equal(t, billing.PaymentConfirm, outcome.Status)
	w.stripe.Confirm(outcome.ClientSecret, false)
	assert.Equal(t, &billing.OpenInvoice{Amount: 2000}, w.account(t).Subscription.OpenInvoice, "the owner did not confirm")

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
	sub := w.buy(t, "team", 1, stripetest.CardWorks)
	w.stripe.Renew(sub, stripetest.CardDeclined)

	account := w.account(t)
	assert.Equal(t, "past_due", account.Subscription.Status)
	assert.Equal(t, &billing.OpenInvoice{Amount: 2000}, account.Subscription.OpenInvoice)
	assert.Nil(t, account.Subscription.NextPayment)
	assert.Equal(t, billing.PlanTeam, w.subscription(t).Plan)
	assert.Equal(t, "past_due", w.subscription(t).Status)
	assert.Equal(t, "open", w.invoices(t)[0].Status)
	w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"team","seats":4}`), http.StatusConflict, "an invoice is not paid")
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

// A new card pays from then on, also a change that is planned. Stripe charges the
// card of the subscription until the customer no longer has it, so that card is
// detached after the new one is the customer's default.
func TestBillingAccount_NewCard(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 3, stripetest.CardWorks)
	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 2)))
	customer := w.subscription(t).StripeCustomerID
	first := w.stripe.Get(sub)["default_payment_method"].(string)

	form := w.openForm(t, `{"kind":"card","return_url":"https://app.test/billing"}`)
	session := w.stripe.Get(form.ID)
	assert.Equal(t, "setup", session["mode"])
	assert.Equal(t, "embedded_page", session["ui_mode"])
	assert.Nil(t, session["managed_payments"], "Stripe has no seller for a form without a payment")
	w.rejected(t, w.finish(t, form.ID), http.StatusConflict, "not complete")
	assert.Equal(t, "4242", w.account(t).Card.Last4, "a form that is closed halfway changes nothing")
	assert.Equal(t, customer, w.stripe.Get(first)["customer"])

	require.True(t, w.stripe.Pay(form.ID, "mastercard", "8431", stripetest.CardWorks))
	before := len(w.stripe.Requests())
	assert.Equal(t, billing.PaymentDone, read[billing.PaymentOutcome](t, w.finish(t, form.ID)).Status)
	assert.Equal(t, []string{"/v1/customers/" + customer, "/v1/payment_methods/" + first + "/detach"}, w.changesSince(before))
	assert.Equal(t, "8431", w.account(t).Card.Last4)
	assert.NotNil(t, w.account(t).Subscription.Scheduled)

	before = len(w.stripe.Requests())
	w.event(t, "evt_card", "checkout.session.completed", w.stripe.Get(form.ID))
	w.event(t, "evt_card_again", "checkout.session.completed", w.stripe.Get(form.ID))
	assert.Empty(t, w.changesSince(before), "the event of the form changes nothing after the page")

	w.stripe.Renew(sub, stripetest.CardWorks)
	assert.Equal(t, "paid", w.invoices(t)[0].Status)
	assert.Equal(t, "8431", w.account(t).Card.Last4)
	assert.Equal(t, 2, w.account(t).Subscription.Seats)

	w.newCard(t, "visa", "1881")
	assert.Equal(t, "1881", w.account(t).Card.Last4)
	w.event(t, "evt_late", "checkout.session.completed", w.stripe.Get(form.ID))
	assert.Equal(t, "1881", w.account(t).Card.Last4, "a late event for an earlier card changes nothing")
}

// The webhook event stores the new card when the owner closes the page after the
// form.
func TestBillingAccount_NewCardWithoutThePage(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, "team", 1, stripetest.CardWorks)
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
	sub := w.buy(t, "team", 1, stripetest.CardWorks)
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
	sub := w.buy(t, "team", 1, stripetest.CardWorks)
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
	sub := w.buy(t, "team", 1, stripetest.CardWorks)
	w.newCard(t, "mastercard", "8431")
	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "cancel", ""))
	w.stripe.Renew(sub, stripetest.CardWorks)
	w.event(t, "evt_end", "customer.subscription.deleted", w.stripe.Get(sub))

	w.buy(t, "team", 1, stripetest.CardWorks)
	assert.Equal(t, "4242", w.account(t).Card.Last4)
	w.newCard(t, "visa", "1881")
	assert.Equal(t, "1881", w.account(t).Card.Last4)
}

// The amounts have the VAT for the address in the payment form, and the price per
// month is without it.
func TestBillingAccount_VAT(t *testing.T) {
	w := newStripeWorkspace(t)
	w.stripe.SetVAT(25)
	w.buy(t, "team", 2, stripetest.CardWorks)

	account := w.account(t)
	assert.Equal(t, int64(4000), account.Subscription.Amount)
	assert.Equal(t, int64(5000), account.Subscription.NextPayment.Amount)
	assert.Equal(t, int64(5000), w.invoices(t)[0].Total)
	assert.Contains(t, w.invoices(t)[0].HostedURL, "invoice.stripe.com")

	preview := w.preview(t, "team", 4)
	assert.Equal(t, int64(8000), preview.Amount)
	assert.InDelta(t, 2500, preview.DueNow, 250, "half of the period for two seats, with 25% VAT")
	read[billing.PaymentOutcome](t, w.change(t, preview))
	assert.Equal(t, preview.DueNow, w.invoices(t)[0].Total)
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
	for _, route := range []string{"preview", "change"} {
		w.rejected(t, w.call(t, http.MethodPost, route, `{"plan":"enterprise","seats":1}`), http.StatusBadRequest, "unknown plan")
		w.rejected(t, w.call(t, http.MethodPost, route, `{"plan":"team","seats":0}`), http.StatusBadRequest, "seats must be from 1 to 999999")
		w.rejected(t, w.call(t, http.MethodPost, route, `{"plan":"team","seats":1000000}`), http.StatusBadRequest, "seats must be from 1 to 999999")
		w.rejected(t, w.call(t, http.MethodPost, route, `{"plan":"pro","seats":1}`), http.StatusBadRequest, "unknown plan")
	}
	w.rejected(t, w.call(t, http.MethodPost, "change", `{"plan":"team","seats":2}`), http.StatusConflict, "no paid plan")
	w.rejected(t, w.call(t, http.MethodPost, "payments", `{"kind":"gift","return_url":"https://app.test/"}`), http.StatusBadRequest, "unknown kind")
	w.rejected(t, w.call(t, http.MethodPost, "payments", `{"kind":"card","return_url":"https://app.test/"}`), http.StatusConflict, "no paid plan")
	w.rejected(t, w.call(t, http.MethodPost, "payments", `{"kind":"plan","plan":"team"}`), http.StatusBadRequest, "return_url")
	w.rejected(t, w.call(t, http.MethodPost, "payments", `{"kind":"card"}`), http.StatusBadRequest, "return_url")
	w.Config.StripeTeamPriceID = ""
	w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"team","seats":2}`), http.StatusServiceUnavailable, "not purchasable")
}

// The page applies a payment on a server without a webhook secret too, and such
// a server rejects every event.
func TestBillingAccount_WithoutAWebhookSecret(t *testing.T) {
	w := newStripeWorkspace(t)
	handler := billing.NewWebhookHandler(w.BillingStore, "")
	handler.SetSubscriptionReader(w.StripeClient)
	w.WebhookHandler = handler

	w.buy(t, "team", 1, stripetest.CardWorks)
	assert.Equal(t, billing.PlanTeam, w.subscription(t).Plan)

	payload, signature := stripetest.Event("", "evt_1", "checkout.session.completed", stripetest.Object{})
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", strings.NewReader(string(payload)))
	req.Header.Set("Stripe-Signature", signature)
	rec := httptest.NewRecorder()
	w.GetEcho().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Error(t, handler.HandleWebhook(payload, signature))
}

// The plans have their prices from Stripe. Without a response from Stripe they can
// still be bought.
func TestBillingAccount_PlansHaveTheirPrices(t *testing.T) {
	type plans struct {
		Plans      []billing.PlanInfo `json:"plans"`
		CreditPack struct {
			Purchasable bool           `json:"purchasable"`
			Price       *billing.Price `json:"price"`
		} `json:"credit_pack"`
		PublishableKey string `json:"publishable_key"`
	}
	w := newStripeWorkspace(t)
	w.stripe.Fail("GET /v1/prices/price_credits", stripetest.Failure{Status: http.StatusBadGateway, Type: "api_error", Message: "down"})

	got := read[plans](t, w.call(t, http.MethodGet, "plans", ""))

	prices := map[billing.Plan]*billing.Price{}
	for _, p := range got.Plans {
		prices[p.ID] = p.Price
		assert.Equal(t, p.ID == billing.PlanTeam, p.Purchasable, p.ID)
	}
	assert.Equal(t, map[billing.Plan]*billing.Price{
		billing.PlanTeam: {Amount: 2000, Currency: "usd"}, billing.PlanEnterprise: nil,
	}, prices)
	assert.Nil(t, got.CreditPack.Price)
	assert.True(t, got.CreditPack.Purchasable)
	assert.Equal(t, "pk_test_1", got.PublishableKey)
}
