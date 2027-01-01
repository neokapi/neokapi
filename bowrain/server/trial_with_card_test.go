package server

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

// openForNew is a server that sells its plans, and a workspace that was created after
// payment opened.
func openForNew(t *testing.T) (twoAccounts, map[string]any) {
	t.Helper()
	s := newTwoAccounts(t)
	s.openPayment(t)
	return s, s.onboard(t, s.admin, "fernwell")
}

// assertReadOnly checks why a workspace is read-only, or with "" that it is not.
func (s twoAccounts) assertReadOnly(t *testing.T, w map[string]any, reason billing.ReadOnlyReason) {
	t.Helper()
	_, got := s.billing(t, w, http.MethodGet, "", "")
	code, answer := callWithToken(t, s.Server, s.admin, http.MethodPost, "/api/v1/"+w["slug"].(string)+"/tokens", `{"name":"ci"}`)
	if reason == "" {
		assert.Nil(t, got["read_only"])
		assert.Less(t, code, 300, "%v", answer)
		return
	}
	if assert.NotNil(t, got["read_only"]) {
		assert.Equal(t, string(reason), got["read_only"].(map[string]any)["reason"])
	}
	assert.Equal(t, http.StatusForbidden, code, "%v", answer)
	assert.Equal(t, string(reason), answer["reason"])
}

func (s twoAccounts) credits(t *testing.T, w map[string]any) int64 {
	t.Helper()
	credits, err := s.BillingStore.CheckCredits(t.Context(), w["id"].(string))
	require.NoError(t, err)
	return credits
}

// counted returns how often the event was reported since the last call of sent.
func counted(events []map[string]any, name string) int {
	n := 0
	for _, event := range events {
		if event["event"] == name {
			n++
		}
	}
	return n
}

// liveEvent delivers an event about an object as the account that sells has it now.
func (s twoAccounts) liveEvent(t *testing.T, eventType, objectID string) {
	t.Helper()
	require.Equal(t, http.StatusOK, s.deliver(t, liveHook, stripeTestSecret, "evt_"+eventType+objectID+time.Now().String(), eventType, s.live.Get(objectID)))
}

// startTrial enters a card in the form of a workspace whose trial is offered, and
// returns the subscription.
func (s twoAccounts) startTrial(t *testing.T, w map[string]any) string {
	t.Helper()
	form := s.live.Get(s.pay(t, w, s.live, teamForm))
	assert.Equal(t, "no_payment_required", form["payment_status"])
	return form["subscription"].(string)
}

// A workspace that is created while payment is open can start the trial of its account
// with a card, and is read-only until then. The trial gives the one-time credits, and
// the first payment gives those of the plan.
func TestTrialWithACard_NewWorkspace(t *testing.T) {
	s, w := openForNew(t)
	assert.Equal(t, "free", w["plan"])
	assert.Equal(t, billing.StatusTrialOffered, s.subscription(t, w).Status)
	s.assertReadOnly(t, w, billing.ReadOnlyTrialOffered)
	assert.Zero(t, s.credits(t, w))
	_, plans := s.billing(t, w, http.MethodGet, "/plans", "")
	assert.Equal(t, map[string]any{"days": 14.0, "credits": float64(billing.FreeTrialGrantCredits)}, plans["trial"])

	code, preview := s.billing(t, w, http.MethodPost, "/preview", `{"plan":"team","seats":1}`)
	require.Equal(t, http.StatusOK, code, "%v", preview)
	assert.Zero(t, preview["due_now"])
	assert.InDelta(t, 2000, preview["amount"], 0)
	assert.InDelta(t, billing.FreeTrialGrantCredits, preview["credits_now"], 0)
	ends, err := time.Parse(time.RFC3339, preview["trial_ends_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 14), ends, time.Minute)

	s.sent()
	sub := s.startTrial(t, w)
	s.liveEvent(t, "customer.subscription.created", sub)
	s.liveEvent(t, "invoice.paid", s.live.Get(sub)["latest_invoice"].(string))

	record := s.subscription(t, w)
	assert.Equal(t, billing.PlanTeam, record.Plan)
	assert.Equal(t, "trialing", record.Status)
	require.NotNil(t, record.TrialEndsAt)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 14), *record.TrialEndsAt, time.Minute)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), s.credits(t, w))
	s.assertReadOnly(t, w, "")
	events := s.sent()
	assert.Equal(t, 1, counted(events, analytics.EventTrialStarted))
	assert.Zero(t, counted(events, analytics.EventTrialConverted))

	// Stripe ends this trial, and the sweeper of the trials without a card does not.
	s.endTrials(t)
	assert.Equal(t, billing.PlanTeam, s.subscription(t, w).Plan)
	s.live.Renew(sub, stripetest.CardWorks)
	invoice := s.live.Get(sub)["latest_invoice"].(string)
	for range 2 {
		s.liveEvent(t, "invoice.paid", invoice)
		s.liveEvent(t, "customer.subscription.updated", sub)
	}
	record = s.subscription(t, w)
	assert.Equal(t, "active", record.Status)
	assert.Nil(t, record.TrialEndsAt)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits+billing.TeamCreditsPerEditor), s.credits(t, w))
	assert.Equal(t, 1, counted(s.sent(), analytics.EventTrialConverted))

	s.live.Renew(sub, stripetest.CardWorks)
	s.liveEvent(t, "invoice.paid", s.live.Get(sub)["latest_invoice"].(string))
	assert.Zero(t, counted(s.sent(), analytics.EventTrialConverted), "a later payment converts nothing")
}

// The owner sees the end of a trial and a failed payment on every page. Another member, and
// the owner of a plan that needs nothing, do not.
func TestPlanNotice(t *testing.T) {
	s, w := openForNew(t)
	notice := func(token string) any {
		t.Helper()
		code, got := callWithToken(t, s.Server, token, http.MethodGet, "/api/v1/"+w["slug"].(string)+"/permissions", "")
		require.Equal(t, http.StatusOK, code, "%v", got)
		return got["plan_notice"]
	}
	assert.Nil(t, notice(s.admin), "the strip of a read-only workspace has the offer")

	sub := s.startTrial(t, w)
	s.liveEvent(t, "customer.subscription.created", sub)
	ends, _ := notice(s.admin).(map[string]any)["trial_ends_at"].(string)
	at, err := time.Parse(time.RFC3339, ends)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 14), at, time.Minute)

	member := s.person(t, "tove")
	_, me := callWithToken(t, s.Server, member, http.MethodGet, "/api/v1/auth/me", "")
	code, got := s.change(t, w, http.MethodPost, "/members", `{"user_id":"`+me["id"].(string)+`","role":"member"}`)
	require.Less(t, code, 300, "%v", got)
	assert.Nil(t, notice(member))

	s.live.Renew(sub, stripetest.CardWorks)
	s.liveEvent(t, "customer.subscription.updated", sub)
	assert.Nil(t, notice(s.admin))
	s.live.Update(sub, stripetest.Object{"status": "past_due"})
	s.liveEvent(t, "customer.subscription.updated", sub)
	assert.Equal(t, map[string]any{"payment_failed": true}, notice(s.admin))
}

// A workspace from before payment opened has 14 days without a card. Then it is
// read-only until its owner subscribes, and the first month is paid at once.
func TestTrialWithoutACard_EndsAndIsPaidAtOnce(t *testing.T) {
	s := newTwoAccounts(t)
	w := s.onboard(t, s.admin, "fernwell")
	s.openPayment(t)
	s.assertReadOnly(t, w, "")

	s.endTrials(t)
	s.assertReadOnly(t, w, billing.ReadOnlyTrialEnded)
	_, preview := s.billing(t, w, http.MethodPost, "/preview", `{"plan":"team","seats":1}`)
	assert.InDelta(t, 2000, preview["due_now"], 0)
	assert.Nil(t, preview["trial_ends_at"])

	form := s.live.Get(s.pay(t, w, s.live, teamForm))
	assert.Equal(t, "paid", form["payment_status"])
	assert.Equal(t, "active", s.subscription(t, w).Status)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits+billing.TeamCreditsPerEditor), s.credits(t, w))
	s.assertReadOnly(t, w, "")
}

// Stripe sets the subscription to active before it takes the first payment. A rejected
// card gives no credits of the plan. The workspace stays open while Stripe tries again,
// and is read-only after the last try.
func TestTrialWithACard_FirstPaymentIsRejected(t *testing.T) {
	s, w := openForNew(t)
	sub := s.startTrial(t, w)

	s.live.Renew(sub, stripetest.CardDeclined)
	s.live.Update(sub, stripetest.Object{"status": "active"})
	s.liveEvent(t, "customer.subscription.updated", sub)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), s.credits(t, w), "active, and not paid")

	s.live.Update(sub, stripetest.Object{"status": "past_due"})
	s.liveEvent(t, "invoice.payment_failed", s.live.Get(sub)["latest_invoice"].(string))
	assert.Equal(t, "past_due", s.subscription(t, w).Status)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), s.credits(t, w))
	s.assertReadOnly(t, w, "")

	s.live.Update(sub, stripetest.Object{"status": "canceled"})
	s.liveEvent(t, "customer.subscription.deleted", sub)
	s.assertReadOnly(t, w, billing.ReadOnlySubscriptionEnded)
	assert.Zero(t, counted(s.sent(), analytics.EventTrialConverted))
}

// A cancellation in the trial costs nothing. The trial goes on to its last day, and the
// account has no other one.
func TestTrialWithACard_Cancel(t *testing.T) {
	s, w := openForNew(t)
	sub := s.startTrial(t, w)
	code, got := s.billing(t, w, http.MethodPost, "/cancel", "")
	require.Equal(t, http.StatusOK, code, "%v", got)
	assert.Equal(t, "trialing", s.subscription(t, w).Status)
	assert.NotNil(t, s.subscription(t, w).CancelAt)
	s.assertReadOnly(t, w, "")

	s.live.Renew(sub, stripetest.CardWorks)
	s.liveEvent(t, "customer.subscription.deleted", sub)
	s.assertReadOnly(t, w, billing.ReadOnlySubscriptionEnded)
	for _, invoice := range s.live.All("invoices") {
		assert.Zero(t, invoice["amount_paid"])
	}

	s.live.SetClock(func() time.Time { return time.Now().Add(time.Minute) })
	form := s.live.Get(s.pay(t, w, s.live, teamForm))
	assert.Equal(t, "paid", form["payment_status"], "a second subscription has no trial")
	assert.Equal(t, "active", s.subscription(t, w).Status)
	s.assertReadOnly(t, s.create(t, s.admin, "northwind"), billing.ReadOnlyNoSubscription)
}

// Each editor takes a seat in a trial with a card too. Other seats cost nothing before
// the first payment, so every change starts at once.
func TestTrialWithACard_Seats(t *testing.T) {
	s, w := openForNew(t)
	sub := s.startTrial(t, w)
	s.person(t, "tove")
	add := func() int {
		code, _ := callWithToken(t, s.Server, s.admin, http.MethodPost, "/api/v1/"+w["slug"].(string)+"/members", `{"user_id":"tove","role":"admin"}`)
		return code
	}
	assert.Equal(t, http.StatusForbidden, add(), "the one seat is taken")

	change := func(seats string) map[string]any {
		code, preview := s.billing(t, w, http.MethodPost, "/preview", `{"plan":"team","seats":`+seats+`}`)
		require.Equal(t, http.StatusOK, code, "%v", preview)
		assert.Equal(t, true, preview["at_once"])
		assert.Zero(t, preview["due_now"])
		assert.Zero(t, preview["credits_now"])
		require.NotNil(t, preview["trial_ends_at"])
		body := `{"plan":"team","seats":` + seats + `,"due_now":0,"proration_date":` + strconv.FormatFloat(preview["proration_date"].(float64), 'f', 0, 64) + `}`
		code, got := s.billing(t, w, http.MethodPost, "/change", body)
		require.Equal(t, http.StatusOK, code, "%v", got)
		assert.Equal(t, "done", got["status"])
		return preview
	}
	assert.InDelta(t, 6000, change("3")["amount"], 0)
	assert.Equal(t, 3, s.subscription(t, w).SeatCount)
	assert.InDelta(t, 4000, change("2")["amount"], 0)
	record := s.subscription(t, w)
	assert.Equal(t, 2, record.SeatCount)
	assert.Zero(t, record.PlannedSeats)
	assert.Equal(t, "trialing", record.Status)
	assert.Less(t, add(), 300)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), s.credits(t, w))

	s.live.Renew(sub, stripetest.CardWorks)
	s.liveEvent(t, "customer.subscription.updated", sub)
	s.liveEvent(t, "invoice.paid", s.live.Get(sub)["latest_invoice"].(string))
	assert.Equal(t, int64(billing.FreeTrialGrantCredits+2*billing.TeamCreditsPerEditor), s.credits(t, w))
}

// The page of Stripe, for a server without a publishable key and for the apps, starts
// the same trial.
func TestTrialWithACard_OnTheStripePage(t *testing.T) {
	s, w := openForNew(t)
	code, got := s.billing(t, w, http.MethodPost, "/checkout", `{"plan":"team","seats":1,"start_now":true,"success_url":"https://app.test/","cancel_url":"https://app.test/"}`)
	require.Equal(t, http.StatusOK, code, "%v", got)
	session := s.live.All("checkout/sessions")[0]
	require.True(t, s.live.Pay(session["id"].(string), "visa", "4242", stripetest.CardWorks))
	s.liveEvent(t, "checkout.session.completed", session["id"].(string))
	assert.Equal(t, "trialing", s.subscription(t, w).Status)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), s.credits(t, w))
}

// An administrator who closes payment again leaves nobody locked out: a workspace whose
// trial has not started is in one without a card. A trial with a card goes on in Stripe.
func TestTrialWithACard_PaymentCloses(t *testing.T) {
	s, w := openForNew(t)
	s.startTrial(t, w)
	waiting := s.onboard(t, s.person(t, "tove"), "northwind")
	_, _, err := s.billingStore().ClosePayment(t.Context(), "admin@bowrain.test", s.trial(), time.Now())
	require.NoError(t, err)
	require.NoError(t, s.PlatformConfig.Refresh(t.Context()))

	assert.Equal(t, "trialing", s.subscription(t, waiting).Status)
	assert.Empty(t, s.subscription(t, waiting).StripeSubscriptionID)
	_, got := s.billing(t, w, http.MethodGet, "", "")
	assert.NotNil(t, got["subscription"].(map[string]any)["trial_ends_at"], "its first payment comes")
}

// A card gives the credits of a trial once in a year. A later trial with it, of another
// account, has all its days and no credits. The first payment gives those of the plan.
func TestTrialWithACard_CreditsOncePerCard(t *testing.T) {
	s, first := openForNew(t)
	sub := s.startTrial(t, first)
	s.liveEvent(t, "customer.subscription.updated", sub)
	_, got := s.billing(t, first, http.MethodGet, "", "")
	assert.InDelta(t, billing.FreeTrialGrantCredits, got["trial_credits"], 0)

	other := s
	other.admin = s.person(t, "ola")
	second := other.onboard(t, other.admin, "millbrook")
	sub = other.startTrial(t, second)
	record := other.subscription(t, second)
	assert.Equal(t, "trialing", record.Status)
	require.NotNil(t, record.TrialEndsAt)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 14), *record.TrialEndsAt, time.Minute)
	other.assertReadOnly(t, second, "")
	assert.Zero(t, other.credits(t, second))
	events, err := s.BillingStore.ListBillingEvents(t.Context(), 10, 0, "trial_without_credits")
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, "The trial has no credits, because its card started another trial before", events[0].Detail)
	_, got = other.billing(t, second, http.MethodGet, "", "")
	assert.InDelta(t, 0, got["trial_credits"], 0)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), s.credits(t, first))

	other.live.Renew(sub, stripetest.CardWorks)
	other.liveEvent(t, "invoice.paid", other.live.Get(sub)["latest_invoice"].(string))
	other.liveEvent(t, "customer.subscription.updated", sub)
	assert.Equal(t, int64(billing.TeamCreditsPerEditor), other.credits(t, second))
	_, got = other.billing(t, second, http.MethodGet, "", "")
	assert.NotContains(t, got, "trial_credits")
}

// The form of Link also takes Cash App in the United States, where one person can have any
// number of accounts. Such a trial has its days, and no credits.
func TestTrialWithACard_NoCreditsWithoutACard(t *testing.T) {
	s, w := openForNew(t)
	_, got := s.billing(t, w, http.MethodPost, "/payments", teamForm)
	form := got["id"].(string)
	require.True(t, s.live.Pay(form, "visa", "4242", stripetest.CardWorks))
	sub := s.live.Get(form)["subscription"].(string)
	method := s.live.Get(sub)["default_payment_method"].(string)
	s.live.Update(method, stripetest.Object{"type": "cashapp", "card": nil, "cashapp": stripetest.Object{"buyer_id": "one"}})
	code, got := s.billing(t, w, http.MethodPost, "/payments/finish", `{"id":"`+form+`"}`)
	require.Equal(t, http.StatusOK, code, "%v", got)

	assert.Equal(t, "trialing", s.subscription(t, w).Status)
	s.assertReadOnly(t, w, "")
	assert.Zero(t, s.credits(t, w))
	_, got = s.billing(t, w, http.MethodGet, "", "")
	assert.InDelta(t, 0, got["trial_credits"], 0)
	events, err := s.BillingStore.ListBillingEvents(t.Context(), 10, 0, "trial_without_credits")
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, "The trial has no credits, because it was not started with a card", events[0].Detail)

	s.live.Renew(sub, stripetest.CardWorks)
	s.liveEvent(t, "invoice.paid", s.live.Get(sub)["latest_invoice"].(string))
	s.liveEvent(t, "customer.subscription.updated", sub)
	assert.Equal(t, int64(billing.TeamCreditsPerEditor), s.credits(t, w))
}

// A test card gives the credits each time, and leaves the same number unused for a real
// trial.
func TestTrialWithACard_SandboxCountsNoCard(t *testing.T) {
	s := newTwoAccounts(t)
	s.openPayment(t)
	for _, name := range []string{"ola", "kari"} {
		tester := s
		tester.admin = s.person(t, name)
		w := tester.onboard(t, tester.admin, "test-of-"+name)
		s.set(t, w, true)
		tester.pay(t, w, s.sandbox, teamForm)
		assert.Equal(t, int64(billing.FreeTrialGrantCredits), s.credits(t, w), name)
	}
	w := s.onboard(t, s.admin, "fernwell")
	s.startTrial(t, w)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), s.credits(t, w))
}
