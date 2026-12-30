package server

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	"github.com/neokapi/neokapi/bowrain/mailer"
)

// buyer is a workspace that pays, on a server that records its emails.
type buyer struct {
	twoAccounts
	w     map[string]any
	sub   string
	mails *recordingSender
}

// newBuyer subscribes to Team with a payment at once.
func newBuyer(t *testing.T, seats int) buyer {
	t.Helper()
	b := newCustomer(t)
	s := b.twoAccounts
	b.w = s.onboard(t, s.admin, "fernwell")
	s.openPayment(t)
	s.endTrials(t)
	form := s.live.Get(s.pay(t, b.w, s.live, `{"kind":"plan","plan":"team","seats":`+strconv.Itoa(seats)+`,"start_now":true,"return_url":"https://app.test/billing"}`))
	b.sub = form["subscription"].(string)
	return b
}

func newCustomer(t *testing.T) buyer {
	t.Helper()
	s := newTwoAccounts(t, func(cfg *Config) { cfg.AppPublicURL = "https://app.example.test" })
	mails := &recordingSender{}
	m, err := mailer.New(mails)
	require.NoError(t, err)
	s.Mailer = m
	s.BillingHooks.Notifier = s.billingNotifier()
	s.WebhookHandler.SetNotifier(s.BillingHooks.Notifier)
	return buyer{twoAccounts: s, mails: mails}
}

func (b buyer) purchases(t *testing.T) []map[string]any {
	t.Helper()
	code, got := b.billing(t, b.w, http.MethodGet, "/purchases", "")
	require.Equal(t, http.StatusOK, code, "%v", got)
	var out []map[string]any
	for _, p := range got["purchases"].([]any) {
		out = append(out, p.(map[string]any))
	}
	return out
}

func (b buyer) withdraw(t *testing.T, purchase map[string]any) string {
	t.Helper()
	code, got := b.billing(t, b.w, http.MethodPost, "/withdraw", `{"id":"`+purchase["id"].(string)+`"}`)
	require.Equal(t, http.StatusOK, code, "%v", got)
	return got["status"].(string)
}

func (b buyer) changeSeats(t *testing.T, seats int) {
	t.Helper()
	n := strconv.Itoa(seats)
	code, preview := b.billing(t, b.w, http.MethodPost, "/preview", `{"plan":"team","seats":`+n+`}`)
	require.Equal(t, http.StatusOK, code, "%v", preview)
	code, got := b.billing(t, b.w, http.MethodPost, "/change", `{"plan":"team","seats":`+n+
		`,"due_now":`+strconv.FormatFloat(preview["due_now"].(float64), 'f', 0, 64)+
		`,"proration_date":`+strconv.FormatFloat(preview["proration_date"].(float64), 'f', 0, 64)+`,"start_now":true}`)
	require.Equal(t, http.StatusOK, code, "%v", got)
}

// refunded is the sum of all refunds in the account that sells.
func (b buyer) refunded() int64 {
	var sum int64
	for _, r := range b.live.All("refunds") {
		sum += r["amount"].(int64)
	}
	return sum
}

// paid is what the customer paid with an invoice.
func (b buyer) paid(invoice string) int64 {
	return b.live.Get(invoice)["amount_paid"].(int64)
}

// mailed returns the subjects of the emails about billing since the last call.
func (b buyer) mailed(t *testing.T) []string {
	t.Helper()
	b.mails.mu.Lock()
	defer b.mails.mu.Unlock()
	var out []string
	for _, m := range b.mails.msgs {
		// The email to a new account is sent beside the request.
		if !strings.HasPrefix(m.subject, "Welcome") {
			assert.Equal(t, "admin@fernwell.test", m.to)
			out = append(out, strings.TrimSuffix(m.subject, " (admin)"))
		}
	}
	b.mails.msgs = nil
	return out
}

func (b buyer) renew(t *testing.T, after time.Duration) string {
	t.Helper()
	b.live.SetClock(func() time.Time { return time.Now().Add(after) })
	b.live.Renew(b.sub, stripetest.CardWorks)
	invoice := b.live.Get(b.sub)["latest_invoice"].(string)
	b.liveEvent(t, "customer.subscription.updated", b.sub)
	b.liveEvent(t, "invoice.paid", invoice)
	return invoice
}

func TestWithdraw_Trial(t *testing.T) {
	b := newCustomer(t)
	b.openPayment(t)
	b.w = b.onboard(t, b.admin, "fernwell")
	b.sub = b.startTrial(t, b.w)
	assert.Equal(t, []string{"Your Team trial has started"}, b.mailed(t))

	list := b.purchases(t)
	require.Len(t, list, 1)
	assert.Equal(t, "trial", list[0]["kind"])
	assert.InDelta(t, 1, list[0]["seats"], 0)
	assert.Zero(t, list[0]["amount"])
	assert.Equal(t, time.Now().UTC().AddDate(0, 0, 14).Format(time.DateOnly), list[0]["withdraw_until"])

	assert.Equal(t, "done", b.withdraw(t, list[0]))
	assert.Equal(t, "canceled", b.live.Get(b.sub)["status"])
	b.assertReadOnly(t, b.w, billing.ReadOnlySubscriptionEnded)
	assert.Empty(t, b.purchases(t))
	assert.Empty(t, b.live.All("refunds"))
	assert.Equal(t, []string{"We received your withdrawal"}, b.mailed(t))

	code, _ := b.billing(t, b.w, http.MethodPost, "/withdraw", `{"id":"`+b.sub+`"}`)
	assert.Equal(t, http.StatusConflict, code, "a second time")
	b.liveEvent(t, "customer.subscription.deleted", b.sub)
	assert.Empty(t, b.mailed(t))
}

// The payment after a trial starts new days for a withdrawal, and a renewal does not.
func TestWithdraw_PlanAfterATrial(t *testing.T) {
	b := newCustomer(t)
	b.openPayment(t)
	b.w = b.onboard(t, b.admin, "fernwell")
	b.sub = b.startTrial(t, b.w)
	b.changeSeats(t, 2)
	require.Len(t, b.purchases(t), 1, "seats cost nothing in a trial")
	b.mailed(t)

	first := b.renew(t, 0)
	assert.Equal(t, []string{"Your Team subscription has started"}, b.mailed(t))
	list := b.purchases(t)
	require.Len(t, list, 1)
	assert.Equal(t, "plan", list[0]["kind"])
	assert.Equal(t, first, list[0]["id"])
	assert.InDelta(t, b.paid(first), list[0]["amount"], 0)

	second := b.renew(t, 24*time.Hour)
	assert.Empty(t, b.mailed(t), "a renewal is not a purchase")
	list = b.purchases(t)
	require.Len(t, list, 1)
	assert.InDelta(t, b.paid(first)+b.paid(second), list[0]["amount"], 0)

	b.withdraw(t, list[0])
	assert.Equal(t, b.paid(first)+b.paid(second), b.refunded())
	b.assertReadOnly(t, b.w, billing.ReadOnlySubscriptionEnded)
}

// Everything that was paid for a subscription comes back, also for seats that were added
// to it, and its credits end. A credit pack is another purchase.
func TestWithdraw_Plan(t *testing.T) {
	b := newBuyer(t, 2)
	assert.Equal(t, []string{"Your Team subscription has started"}, b.mailed(t))
	first := b.live.Get(b.sub)["latest_invoice"].(string)
	b.changeSeats(t, 3)
	added := b.live.Get(b.sub)["latest_invoice"].(string)
	b.pay(t, b.w, b.live, packForm)
	assert.Equal(t, []string{"You added seats", "You bought AI credits"}, b.mailed(t))

	list := b.purchases(t)
	require.Len(t, list, 3)
	kinds := map[any]map[string]any{}
	for _, p := range list {
		kinds[p["kind"]] = p
	}
	assert.InDelta(t, b.paid(added), kinds["seats"]["amount"], 0)
	assert.InDelta(t, 1, kinds["seats"]["seats"], 0)
	assert.InDelta(t, billing.CreditPackCredits, kinds["credit_pack"]["credits"], 0)
	assert.InDelta(t, b.paid(first)+b.paid(added), kinds["plan"]["amount"], 0)

	b.withdraw(t, kinds["plan"])
	assert.Equal(t, b.paid(first)+b.paid(added), b.refunded())
	list = b.purchases(t)
	require.Len(t, list, 1, "the seats went with the subscription")
	assert.Equal(t, "credit_pack", list[0]["kind"])
	assert.Equal(t, int64(billing.FreeTrialGrantCredits+billing.CreditPackCredits), b.credits(t, b.w))

	b.assertReadOnly(t, b.w, billing.ReadOnlySubscriptionEnded)
	b.withdraw(t, list[0])
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), b.credits(t, b.w), "also from a read-only workspace")

	// The workspace can subscribe again.
	b.endTrials(t)
	b.pay(t, b.w, b.live, teamForm)
	b.assertReadOnly(t, b.w, "")
}

func TestWithdraw_Seats(t *testing.T) {
	b := newBuyer(t, 2)
	first := b.live.Get(b.sub)["latest_invoice"].(string)
	before := b.credits(t, b.w)
	b.changeSeats(t, 5)
	added := b.live.Get(b.sub)["latest_invoice"].(string)
	require.Greater(t, b.credits(t, b.w), before)
	b.changeSeats(t, 1) // from the next period
	require.Equal(t, 1, b.subscription(t, b.w).PlannedSeats)

	b.withdraw(t, b.purchases(t)[0])
	assert.Equal(t, b.paid(added), b.refunded())
	assert.Equal(t, before, b.credits(t, b.w))
	record := b.subscription(t, b.w)
	assert.Equal(t, 2, record.SeatCount)
	assert.Equal(t, 1, record.PlannedSeats, "the smaller number stays planned")
	assert.Equal(t, billing.PlanTeam, record.Plan)

	list := b.purchases(t)
	require.Len(t, list, 1)
	assert.InDelta(t, b.paid(first), list[0]["amount"], 0, "what is left of the payments")
	b.withdraw(t, list[0])
	assert.Equal(t, b.paid(first)+b.paid(added), b.refunded())
}

// Added seats are in the next renewal too. Their part of it comes back, with its credits,
// also after a withdrawal from seats that were added before.
func TestWithdraw_SeatsAfterARenewal(t *testing.T) {
	b := newBuyer(t, 1)
	b.changeSeats(t, 3)
	one := b.live.Get(b.sub)["latest_invoice"].(string)
	b.live.SetClock(func() time.Time { return time.Now().Add(time.Hour) })
	b.changeSeats(t, 5)
	two := b.live.Get(b.sub)["latest_invoice"].(string)
	byID := func(id string) map[string]any {
		for _, p := range b.purchases(t) {
			if p["id"] == id {
				return p
			}
		}
		require.Fail(t, "no such purchase")
		return nil
	}

	b.withdraw(t, byID(one))
	assert.Equal(t, 3, b.subscription(t, b.w).SeatCount)
	refunded := b.refunded()
	renewal := b.renew(t, 24*time.Hour)
	before := b.credits(t, b.w)

	back := b.paid(two) + b.paid(renewal)*2/3
	assert.InDelta(t, back, byID(two)["amount"], 1)
	b.withdraw(t, byID(two))
	assert.InDelta(t, refunded+back, b.refunded(), 1)
	assert.Equal(t, 1, b.subscription(t, b.w).SeatCount)
	assert.Equal(t, before-2*billing.TeamCreditsPerEditor, b.credits(t, b.w))
}

// Two purchases of seats, one of which is planned to go: the renewal has one added seat,
// so one part of it comes back. The order of the withdrawals does not matter, and the
// first seat stays paid.
func TestWithdraw_SeatsTwiceAfterARenewal(t *testing.T) {
	for _, order := range [][2]int{{0, 1}, {1, 0}} {
		b := newBuyer(t, 1)
		b.changeSeats(t, 2)
		bought := []string{b.live.Get(b.sub)["latest_invoice"].(string)}
		b.live.SetClock(func() time.Time { return time.Now().Add(time.Hour) })
		b.changeSeats(t, 3)
		bought = append(bought, b.live.Get(b.sub)["latest_invoice"].(string))
		b.changeSeats(t, 2) // from the next period
		renewal := b.renew(t, 24*time.Hour)

		for _, i := range order {
			b.withdraw(t, map[string]any{"id": bought[i]})
		}
		assert.InDelta(t, b.paid(bought[0])+b.paid(bought[1])+b.paid(renewal)/2, b.refunded(), 1, "order %v", order)
		assert.Equal(t, 1, b.subscription(t, b.w).SeatCount)
	}
}

// Seats that were removed before the purchase are not in its number of seats before.
func TestWithdraw_SeatsBoughtAfterAWithdrawal(t *testing.T) {
	b := newBuyer(t, 1)
	b.changeSeats(t, 2)
	b.withdraw(t, b.purchases(t)[0])
	b.live.SetClock(func() time.Time { return time.Now().Add(time.Hour) })
	b.changeSeats(t, 2)
	added := b.live.Get(b.sub)["latest_invoice"].(string)
	b.changeSeats(t, 1) // from the next period
	refunded := b.refunded()
	b.renew(t, 24*time.Hour)

	b.withdraw(t, map[string]any{"id": added})
	assert.Equal(t, refunded+b.paid(added), b.refunded(), "the renewal has only the first seat")
	assert.Equal(t, 1, b.subscription(t, b.w).SeatCount)
}

// A renewal whose payment failed has the withdrawn seats too. Their part comes back after
// the payment.
func TestWithdraw_SeatsBeforeARenewalIsPaid(t *testing.T) {
	b := newBuyer(t, 3)
	trial := b.credits(t, b.w) - 3*billing.TeamCreditsPerEditor
	b.changeSeats(t, 4)
	added := b.live.Get(b.sub)["latest_invoice"].(string)
	b.changeSeats(t, 3) // from the next period, which has none of the added seats
	b.withdraw(t, b.purchases(t)[0])
	b.live.SetClock(func() time.Time { return time.Now().Add(time.Hour) })
	b.changeSeats(t, 5)
	two := b.live.Get(b.sub)["latest_invoice"].(string)
	b.mailed(t)
	b.live.SetClock(func() time.Time { return time.Now().Add(24 * time.Hour) })
	b.live.Renew(b.sub, stripetest.CardDeclined)
	renewal := b.live.Get(b.sub)["latest_invoice"].(string)
	b.liveEvent(t, "customer.subscription.updated", b.sub)

	assert.Equal(t, "received", b.withdraw(t, map[string]any{"id": two}))
	assert.Equal(t, 3, b.subscription(t, b.w).SeatCount)
	assert.Equal(t, b.paid(added)+b.paid(two), b.refunded())
	assert.Contains(t, b.mailed(t), "We received your withdrawal")
	store := b.BillingStore.(billing.PurchaseStore)
	b.finishWithdrawals(t.Context(), store)
	assert.Equal(t, b.paid(added)+b.paid(two), b.refunded(), "nothing is paid yet")

	b.live.AddCard(b.live.Get(b.sub)["customer"].(string), "visa", "4242", stripetest.CardWorks)
	b.live.Update(b.live.Get(b.sub)["default_payment_method"].(string), stripetest.Object{"test_result": string(stripetest.CardWorks)})
	code, got := b.billing(t, b.w, http.MethodPost, "/pay", "")
	require.Equal(t, http.StatusOK, code, "%v", got)
	require.Equal(t, "paid", b.live.Get(renewal)["status"])
	b.finishWithdrawals(t.Context(), store)
	assert.InDelta(t, b.paid(added)+b.paid(two)+b.paid(renewal)*2/5, b.refunded(), 1)
	assert.EqualValues(t, 3*billing.TeamCreditsPerEditor, b.credits(t, b.w)-trial)
	left, err := store.UnsettledWithdrawals(t.Context())
	require.NoError(t, err)
	assert.Empty(t, left)
}

// use charges credits until left of them are there.
func (b buyer) use(t *testing.T, left int64) {
	t.Helper()
	all := b.credits(t, b.w)
	require.NoError(t, b.BillingStore.DeductCredits(t.Context(), b.w["id"].(string), all-left, "ai_translation", "job-"+strconv.FormatInt(all, 10)))
}

// The price of the used credits does not come back.
func TestWithdraw_CreditPack(t *testing.T) {
	b := newBuyer(t, 1)
	session := b.pay(t, b.w, b.live, packForm)
	paid := b.live.Get(session)["amount_total"].(int64)
	b.mailed(t)
	id := b.w["id"].(string)

	list := b.purchases(t)
	assert.Equal(t, session, list[0]["id"])
	assert.InDelta(t, paid, list[0]["amount"], 0)
	b.use(t, billing.CreditPackCredits)
	assert.InDelta(t, paid, b.purchases(t)[0]["amount"], 0, "the credits of the plan are used first")
	b.use(t, billing.CreditPackCredits/4)
	list = b.purchases(t)
	assert.InDelta(t, paid, list[0]["paid"], 0)
	assert.InDelta(t, paid/4, list[0]["amount"], 1)
	assert.InDelta(t, billing.CreditPackCredits*3/4, list[0]["used_credits"], 0)
	b.withdraw(t, list[0])
	assert.InDelta(t, paid/4, b.refunded(), 1)
	assert.Zero(t, b.credits(t, b.w))
	b.assertReadOnly(t, b.w, "")
	assert.Equal(t, []string{"We received your withdrawal"}, b.mailed(t))

	usage, err := b.BillingStore.GetUsageByOperation(t.Context(), id, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.NotContains(t, usage, "withdrawal", "credits that went back were not used")
}

// Seats are a purchase, so they cannot be bought on a page of Stripe, where nobody asks
// for an immediate start.
func TestWithdraw_SeatsAreNotForSaleAtStripe(t *testing.T) {
	b := newBuyer(t, 1)
	code, got := b.billing(t, b.w, http.MethodPost, "/checkout",
		`{"plan":"team","seats":2,"start_now":true,"success_url":"https://app.test/","cancel_url":"https://app.test/"}`)
	require.Equal(t, http.StatusOK, code, "%v", got)
	assert.Equal(t, "manage", got["kind"])
	b.changeSeats(t, 2)
	list, err := b.BillingStore.(billing.PurchaseStore).OpenPurchases(t.Context(), b.w["id"].(string), time.Now())
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, p := range list {
		assert.True(t, p.StartRequested, p.Kind)
	}
}

// Bowrain can charge for used credits only when the customer asked for a start before the
// days for a withdrawal are over. The routes reject a purchase without it, and one that
// was made at Stripe has no such request.
func TestWithdraw_WithoutARequestToStart(t *testing.T) {
	b := newBuyer(t, 1)
	for path, body := range map[string]string{
		"/payments":    `{"kind":"credit_pack","return_url":"https://app.test/billing"}`,
		"/buy-credits": `{"success_url":"https://app.test/ok","cancel_url":"https://app.test/back"}`,
		"/change":      `{"plan":"team","seats":2}`,
	} {
		code, got := b.billing(t, b.w, http.MethodPost, path, body)
		assert.Equal(t, http.StatusBadRequest, code, path)
		assert.Contains(t, got["error"], "start_now", path)
	}

	id := b.w["id"].(string)
	store := b.BillingStore.(billing.PurchaseStore)
	first := b.live.Get(b.sub)["latest_invoice"].(string)
	b.use(t, 0)
	assert.Zero(t, b.purchases(t)[0]["amount"])
	list, err := store.OpenPurchases(t.Context(), id, time.Now())
	require.NoError(t, err)
	require.True(t, list[0].StartRequested)
	list[0].StartRequested = false
	w, err := b.StripeClient.WithdrawalOf(t.Context(), store, list[0])
	require.NoError(t, err)
	assert.Equal(t, b.paid(first), w.Amount)
	assert.Zero(t, w.UsedCredits)
}

// The credits of a period are for all payments in it. So each payment gives back the same
// part, whatever seat used them.
func TestWithdraw_UsedCreditsOfAPlan(t *testing.T) {
	b := newBuyer(t, 1)
	first := b.live.Get(b.sub)["latest_invoice"].(string)
	b.changeSeats(t, 2)
	added := b.live.Get(b.sub)["latest_invoice"].(string)
	all := b.credits(t, b.w) - billing.FreeTrialGrantCredits
	b.use(t, billing.FreeTrialGrantCredits+all*3/4)

	paid := b.paid(first) + b.paid(added)
	for _, p := range b.purchases(t) {
		if p["kind"] == "plan" {
			assert.InDelta(t, all/4, p["used_credits"], 1)
			b.withdraw(t, p)
		}
	}
	assert.InDelta(t, paid*3/4, b.refunded(), 2)
	assert.EqualValues(t, billing.FreeTrialGrantCredits, b.credits(t, b.w))
}

// A purchase of seats and one of the plan never give back more than what is unused.
func TestWithdraw_UsedCreditsOfSeats(t *testing.T) {
	b := newBuyer(t, 1)
	first := b.live.Get(b.sub)["latest_invoice"].(string)
	b.changeSeats(t, 2)
	added := b.live.Get(b.sub)["latest_invoice"].(string)
	granted := b.credits(t, b.w) - billing.FreeTrialGrantCredits - billing.TeamCreditsPerEditor
	b.use(t, billing.FreeTrialGrantCredits+granted/2)

	b.withdraw(t, map[string]any{"id": added})
	assert.InDelta(t, b.paid(added)/2, b.refunded(), 1)
	assert.EqualValues(t, billing.FreeTrialGrantCredits, b.credits(t, b.w))
	list := b.purchases(t)
	require.Len(t, list, 1)
	assert.Equal(t, first, list[0]["id"])
	assert.Zero(t, list[0]["amount"], "its credits are used")
	assert.Equal(t, "done", b.withdraw(t, list[0]))
	assert.InDelta(t, b.paid(added)/2, b.refunded(), 1)
	b.assertReadOnly(t, b.w, billing.ReadOnlySubscriptionEnded)
}

// The part of added seats in a renewal is paid back once.
func TestWithdraw_PlanAfterSeatsInARenewal(t *testing.T) {
	b := newBuyer(t, 1)
	first := b.live.Get(b.sub)["latest_invoice"].(string)
	b.changeSeats(t, 2)
	added := b.live.Get(b.sub)["latest_invoice"].(string)
	renewal := b.renew(t, 24*time.Hour)
	b.use(t, billing.FreeTrialGrantCredits+billing.TeamCreditsPerEditor*3/2)

	b.withdraw(t, map[string]any{"id": added})
	seats := b.paid(added) + b.paid(renewal)/2
	assert.InDelta(t, seats, b.refunded(), 1, "the credits of the plan are used first")
	b.withdraw(t, map[string]any{"id": first})
	assert.InDelta(t, seats+b.paid(first)+b.paid(renewal)/4, b.refunded(), 2)
}

// Each payment for added seats counts with the use of its own credits.
func TestWithdraw_UsedCreditsAfterARenewal(t *testing.T) {
	b := newBuyer(t, 1)
	b.changeSeats(t, 2)
	added := b.live.Get(b.sub)["latest_invoice"].(string)
	renewal := b.renew(t, 24*time.Hour)
	b.use(t, billing.FreeTrialGrantCredits+billing.TeamCreditsPerEditor/2)

	b.withdraw(t, map[string]any{"id": added})
	assert.InDelta(t, b.paid(added)+b.paid(renewal)/4, b.refunded(), 2)
	assert.EqualValues(t, billing.FreeTrialGrantCredits, b.credits(t, b.w))
}

// Work that runs is charged when it ends. A withdrawal in the meantime counts it.
func TestWithdraw_WhileWorkRuns(t *testing.T) {
	b := newBuyer(t, 1)
	session := b.pay(t, b.w, b.live, packForm)
	paid := b.live.Get(session)["amount_total"].(int64)
	reserve := func(credits int64) {
		_, outcome, err := b.BillingStore.(billing.CreditReserver).ReserveCredits(t.Context(), b.w["id"].(string), "job-1", credits)
		require.NoError(t, err)
		require.Equal(t, billing.CreditsReserved, outcome)
	}
	reserve(billing.TeamCreditsPerEditor)
	assert.InDelta(t, paid, b.purchases(t)[0]["amount"], 0, "the plan pays for the work")
	b.use(t, billing.CreditPackCredits)
	reserve(billing.CreditPackCredits / 5)
	assert.InDelta(t, paid*4/5, b.purchases(t)[0]["amount"], 1)
	b.withdraw(t, b.purchases(t)[0])
	assert.InDelta(t, paid*4/5, b.refunded(), 1)
	assert.EqualValues(t, billing.CreditPackCredits/5, b.credits(t, b.w))
}

// A withdrawal counts when Stripe does not answer, and the server completes it later.
// What was done before is not done again.
func TestWithdraw_CompletesLater(t *testing.T) {
	b := newBuyer(t, 1)
	first := b.live.Get(b.sub)["latest_invoice"].(string)
	b.changeSeats(t, 3)
	b.changeSeats(t, 1)
	added := b.live.Get(b.sub)["latest_invoice"].(string)
	b.mailed(t)
	list := b.purchases(t)
	store := b.BillingStore.(billing.PurchaseStore)
	broken := stripetest.Failure{Status: http.StatusInternalServerError, Type: "api_error", Message: "An unknown error occurred"}

	b.live.Fail("POST /v1/refunds", broken)
	assert.Equal(t, "received", b.withdraw(t, list[0]))
	assert.Equal(t, []string{"We received your withdrawal"}, b.mailed(t), "it does not wait for the money")
	require.Len(t, b.purchases(t), 1, "it cannot be withdrawn again")
	b.finishWithdrawals(t.Context(), store)
	assert.Zero(t, b.refunded())

	// The credits went back at once, so what is used from now on changes nothing.
	b.use(t, 0)
	b.live.Fail("POST /v1/refunds", stripetest.Failure{})
	for range 2 {
		b.finishWithdrawals(t.Context(), store)
	}
	assert.Equal(t, b.paid(added), b.refunded())
	assert.Equal(t, 1, b.subscription(t, b.w).SeatCount)
	assert.Empty(t, b.mailed(t))
	assert.InDelta(t, b.paid(first), b.purchases(t)[0]["paid"], 0)
	assert.Zero(t, b.purchases(t)[0]["amount"])
}

// Link can refund a payment too.
func TestWithdraw_AlreadyRefunded(t *testing.T) {
	b := newBuyer(t, 1)
	session := b.pay(t, b.w, b.live, packForm)
	b.live.Create("refunds", stripetest.Object{
		"object": "refund", "payment_intent": b.live.Get(session)["payment_intent"], "amount": b.live.Get(session)["amount_total"], "status": "succeeded",
	})
	list := b.purchases(t)
	require.Len(t, list, 1)
	assert.Equal(t, "plan", list[0]["kind"])
}

func TestWithdraw_WhoAndWhen(t *testing.T) {
	b := newBuyer(t, 1)
	id := b.w["id"].(string)
	purchase := b.purchases(t)[0]
	member := b.person(t, "tove")
	require.Less(t, func() int {
		code, _ := callWithToken(t, b.Server, b.admin, http.MethodPost, "/api/v1/"+b.w["slug"].(string)+"/members", `{"user_id":"tove","role":"member"}`)
		return code
	}(), 300)
	for _, call := range [][2]string{{http.MethodGet, "/purchases"}, {http.MethodPost, "/withdraw"}} {
		code, _ := callWithToken(t, b.Server, member, call[0], "/api/v1/"+b.w["slug"].(string)+"/billing"+call[1], `{"id":"`+purchase["id"].(string)+`"}`)
		assert.Equal(t, http.StatusForbidden, code, call[1])
	}
	code, _ := b.billing(t, b.w, http.MethodPost, "/withdraw", `{}`)
	assert.Equal(t, http.StatusBadRequest, code)

	// The last day is the 14th after the purchase. A weekend or a public holiday can
	// move it, so the server accepts some days more.
	store := b.BillingStore.(billing.PurchaseStore)
	day := time.Now().UTC().Truncate(24 * time.Hour)
	for days, want := range map[int]int{14: 1, 19: 1, 20: 0} {
		open, err := store.OpenPurchases(t.Context(), id, day.AddDate(0, 0, days).Add(23*time.Hour))
		require.NoError(t, err)
		assert.Len(t, open, want, "after %d days", days)
	}
}

// refund pays back an amount of a payment as Link does, and delivers both events about it.
func (b buyer) refundByLink(t *testing.T, intent any, amount int64) {
	t.Helper()
	id := b.live.Create("refunds", stripetest.Object{
		"object": "refund", "payment_intent": intent, "amount": amount, "currency": "usd", "status": "succeeded",
	})
	b.liveEvent(t, "refund.created", id)
	b.liveEvent(t, "refund.updated", id)
}

func (b buyer) intent(invoice string) any {
	payments := b.live.Get(invoice)["payments"].(stripetest.Object)["data"].([]any)
	return payments[0].(stripetest.Object)["payment"].(stripetest.Object)["payment_intent"]
}

// A refund by Link takes back the credits of its part of the payment, once.
func TestRefundByLink_CreditPack(t *testing.T) {
	b := newBuyer(t, 1)
	session := b.live.Get(b.pay(t, b.w, b.live, packForm))
	paid := session["amount_total"].(int64)
	before := b.credits(t, b.w)

	b.refundByLink(t, session["payment_intent"], paid/2)
	assert.InDelta(t, before-billing.CreditPackCredits/2, b.credits(t, b.w), 1)

	list := b.purchases(t)
	assert.Equal(t, session["id"], list[0]["id"])
	assert.InDelta(t, paid-paid/2, list[0]["amount"], 0, "the rest of the credits is unused")
	assert.Nil(t, list[0]["used_credits"])

	b.refundByLink(t, session["payment_intent"], paid-paid/2)
	assert.InDelta(t, before-billing.CreditPackCredits, b.credits(t, b.w), 1)
	usage, err := b.BillingStore.GetUsageByOperation(t.Context(), b.w["id"].(string), time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, usage, "credits that went back were not used")
}

// Used credits cannot be taken back, and the credits of another payment stay.
func TestRefundByLink_UsedCredits(t *testing.T) {
	b := newBuyer(t, 1)
	b.use(t, billing.TeamCreditsPerEditor/4)
	first := b.live.Get(b.sub)["latest_invoice"].(string)
	session := b.live.Get(b.pay(t, b.w, b.live, packForm))

	b.refundByLink(t, b.intent(first), b.paid(first))
	assert.EqualValues(t, billing.FreeTrialGrantCredits+billing.CreditPackCredits, b.credits(t, b.w), "the trial and the pack are not of this payment")
	assert.Equal(t, "active", b.subscription(t, b.w).Status, "the subscription is the one in Stripe")

	b.use(t, 0)
	b.refundByLink(t, session["payment_intent"], session["amount_total"].(int64))
	assert.Zero(t, b.credits(t, b.w))
}

// The part of a renewal that Link paid back counts for the seats in it.
func TestRefundByLink_BeforeAWithdrawalFromSeats(t *testing.T) {
	b := newBuyer(t, 1)
	b.changeSeats(t, 2)
	renewal := b.renew(t, 31*24*time.Hour)
	b.refundByLink(t, b.intent(renewal), b.paid(renewal)/2)

	seats := b.purchases(t)[0]
	require.Equal(t, "seats", seats["kind"])
	assert.Nil(t, seats["used_credits"])
	assert.InDelta(t, seats["paid"], seats["amount"], 0, "no credits were used")
}

// The refund of a withdrawal is Bowrain's own, and changes the credits once.
func TestRefundByLink_NotForAWithdrawal(t *testing.T) {
	b := newBuyer(t, 1)
	b.pay(t, b.w, b.live, packForm)
	b.pay(t, b.w, b.live, packForm)
	b.withdraw(t, b.purchases(t)[0])
	left := b.credits(t, b.w)
	refunds := b.live.All("refunds")
	require.Len(t, refunds, 1)
	b.liveEvent(t, "refund.created", refunds[0]["id"].(string))
	assert.Equal(t, left, b.credits(t, b.w))
}

// A dispute that the customer won is a refund too. Until it is closed the credits stay,
// but a withdrawal does not pay the same money back.
func TestRefundByLink_Dispute(t *testing.T) {
	b := newBuyer(t, 1)
	session := b.live.Get(b.pay(t, b.w, b.live, packForm))
	before := b.credits(t, b.w)
	dispute := b.live.Create("disputes", stripetest.Object{
		"object": "dispute", "payment_intent": session["payment_intent"], "amount": session["amount_total"], "currency": "usd", "status": "under_review",
	})
	b.liveEvent(t, "charge.dispute.closed", dispute)
	assert.Equal(t, before, b.credits(t, b.w))
	assert.Equal(t, "plan", b.purchases(t)[0]["kind"], "nothing is left to pay back for the pack")

	b.live.Update(dispute, stripetest.Object{"status": "lost"})
	b.liveEvent(t, "charge.dispute.closed", dispute)
	assert.Equal(t, before-billing.CreditPackCredits, b.credits(t, b.w))
}

// A refund can arrive before the credits of its payment. They are then taken back when
// they come, once.
func TestRefundByLink_BeforeTheCredits(t *testing.T) {
	b := newBuyer(t, 1)
	id := b.w["id"].(string)
	before := b.credits(t, b.w)
	store := b.BillingStore.(billing.PurchaseStore)

	taken, err := store.TakeBackRefunded(t.Context(), billing.PaymentRefund{
		ID: "re_early", Amount: 250, Currency: "usd",
		WorkspaceID: id, Payment: "cs_test_early", Paid: 500,
	})
	require.NoError(t, err)
	assert.Zero(t, taken)
	assert.Equal(t, before, b.credits(t, b.w), "the credits of other payments stay")

	pack := stripetest.Object{
		"id": "cs_test_early", "object": "checkout.session", "payment_status": "paid",
		"metadata": stripetest.Object{"workspace_id": id, "type": "credit_pack"},
	}
	b.live.Create("checkout/sessions", pack)
	for range 2 {
		b.liveEvent(t, "checkout.session.completed", "cs_test_early")
		assert.Equal(t, before+billing.CreditPackCredits/2, b.credits(t, b.w))
	}

	// The same for the credits of a renewal.
	b.live.SetClock(func() time.Time { return time.Now().Add(31 * 24 * time.Hour) })
	b.live.Renew(b.sub, stripetest.CardWorks)
	invoice := b.live.Get(b.sub)["latest_invoice"].(string)
	b.refundByLink(t, b.intent(invoice), b.paid(invoice))
	b.liveEvent(t, "customer.subscription.updated", b.sub)
	b.liveEvent(t, "invoice.paid", invoice)
	moved, err := b.BillingStore.GetNetByOperation(t.Context(), id, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, -billing.CreditPackCredits/2-billing.TeamCreditsPerEditor, moved["refund"], "all credits of the renewal went back")
}

// Stripe can report the same money twice. The credits of another purchase stay.
func TestRefundByLink_SameMoneyTwice(t *testing.T) {
	b := newBuyer(t, 1)
	b.pay(t, b.w, b.live, packForm)
	refunded := b.live.Get(b.pay(t, b.w, b.live, packForm))
	withdrawn := b.live.Get(b.pay(t, b.w, b.live, packForm))
	before := b.credits(t, b.w)
	b.refundByLink(t, refunded["payment_intent"], refunded["amount_total"].(int64))
	for _, p := range b.purchases(t) {
		if p["id"] == withdrawn["id"] {
			b.withdraw(t, p)
		}
	}
	for _, session := range []stripetest.Object{refunded, withdrawn} {
		b.liveEvent(t, "charge.dispute.closed", b.live.Create("disputes", stripetest.Object{
			"object": "dispute", "payment_intent": session["payment_intent"], "amount": session["amount_total"], "currency": "usd", "status": "prevented",
		}))
	}
	assert.Equal(t, before-2*billing.CreditPackCredits, b.credits(t, b.w))
}

// A payment for something else has no workspace, and Stripe gets a normal response.
func TestRefundByLink_AnotherPayment(t *testing.T) {
	b := newBuyer(t, 1)
	before := b.credits(t, b.w)
	b.refundByLink(t, b.live.Create("payment_intents", stripetest.Object{"object": "payment_intent"}), 500)
	assert.Equal(t, before, b.credits(t, b.w))
}
