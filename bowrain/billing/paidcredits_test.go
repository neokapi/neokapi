package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

// month is the credits of a paid month.
const month = int64(TeamMonthlyCredits)

func invoiceLine(amount int64, start, end time.Time, proration bool) *stripe.InvoiceLineItem {
	return &stripe.InvoiceLineItem{
		Amount: amount, Quantity: 1,
		Period: &stripe.Period{Start: start.Unix(), End: end.Unix()},
		Parent: &stripe.InvoiceLineItemParent{SubscriptionItemDetails: &stripe.InvoiceLineItemParentSubscriptionItemDetails{Proration: proration}},
	}
}

func TestCreditsOfLines(t *testing.T) {
	from := time.Date(2027, 6, 10, 9, 0, 0, 0, time.UTC)
	to := from.Add(30 * day)
	half := from.Add(15 * day)
	later := to.AddDate(0, 1, 0)

	for name, tc := range map[string]struct {
		lines []*stripe.InvoiceLineItem
		want  PaidCredits
	}{
		"a payment": {[]*stripe.InvoiceLineItem{invoiceLine(4900, from, to, false)}, PaidCredits{From: from, Until: to, Credits: month}},
		"a change in the middle of a period": {[]*stripe.InvoiceLineItem{
			invoiceLine(-1000, half, to, true), invoiceLine(2450, half, to, true),
		}, PaidCredits{}},
		"a renewal with a change of the period before": {[]*stripe.InvoiceLineItem{
			invoiceLine(4900, to, later, false),
			invoiceLine(-1000, half, to, true), invoiceLine(2450, half, to, true),
		}, PaidCredits{From: to, Until: later, Credits: month}},
		"a trial": {[]*stripe.InvoiceLineItem{invoiceLine(0, half, to, false)}, PaidCredits{}},
		"a year gives the credits of one month": {[]*stripe.InvoiceLineItem{
			invoiceLine(49000, from, from.AddDate(1, 0, 0), false),
		}, PaidCredits{From: from, Until: from.AddDate(1, 0, 0), Credits: month}},
		"no lines": {nil, PaidCredits{}},
	} {
		t.Run(name, func(t *testing.T) {
			lines := &stripe.InvoiceLineItemList{Data: tc.lines}
			sub := StripeSubscription{ID: "sub_1", Plan: PlanTeam, PeriodStart: from, PeriodEnd: to}
			assert.Equal(t, tc.want, creditsOfLines(lines, sub))
			sub.Plan = PlanEnterprise
			assert.Equal(t, PaidCredits{}, creditsOfLines(lines, sub), "Enterprise has no limit on credits")
		})
	}
	assert.Equal(t, PaidCredits{}, creditsOfLines(nil, StripeSubscription{}))
}

// A discount of 100% leaves nothing to pay, and the lines keep their amounts. The
// customer gets the credits.
func TestPaidCredits_WithAFullDiscount(t *testing.T) {
	from := time.Date(2027, 6, 10, 9, 0, 0, 0, time.UTC)
	to := from.Add(30 * day)
	inv := &stripe.Invoice{
		ID: "in_1", Status: stripe.InvoiceStatusPaid, Subtotal: 4900, Total: 0, AmountPaid: 0,
		Lines: &stripe.InvoiceLineItemList{Data: []*stripe.InvoiceLineItem{invoiceLine(4900, from, to, false)}},
	}
	team := StripeSubscription{ID: "sub_1", Plan: PlanTeam}
	paid, err := paidCreditsOf(inv, team)
	require.NoError(t, err)
	assert.Equal(t, PaidCredits{InvoiceID: "in_1", SubscriptionID: "sub_1", Plan: PlanTeam, From: from, Until: to, Credits: month}, paid)
	inv.Status = stripe.InvoiceStatusOpen
	paid, err = paidCreditsOf(inv, team)
	require.NoError(t, err)
	assert.Equal(t, PaidCredits{InvoiceID: "in_1", SubscriptionID: "sub_1", Plan: PlanTeam}, paid)
}

// The first payment after a trial starts the days for a withdrawal again, also when
// somebody ends the trial early in Stripe. Its period then starts a second after the trial.
// The payment for a higher plan starts them again too.
func TestPaidCredits_FirstAfterATrial(t *testing.T) {
	trialEnd := time.Date(2027, 1, 14, 9, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		from              time.Time
		reason            stripe.InvoiceBillingReason
		afterTrial, first bool
	}{
		"the trial ends by itself": {trialEnd, stripe.InvoiceBillingReasonSubscriptionCycle, true, true},
		"somebody ends it early":   {trialEnd.Add(time.Second), stripe.InvoiceBillingReasonSubscriptionUpdate, true, true},
		"the renewal after it":     {trialEnd.AddDate(0, 1, 0), stripe.InvoiceBillingReasonSubscriptionCycle, false, false},
		"a higher plan":            {trialEnd.AddDate(0, 0, 9), stripe.InvoiceBillingReasonSubscriptionUpdate, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			line := invoiceLine(4900, tc.from, tc.from.AddDate(0, 1, 0), false)
			paid, err := paidCreditsOf(&stripe.Invoice{
				ID: "in_1", Status: stripe.InvoiceStatusPaid, BillingReason: tc.reason,
				Lines: &stripe.InvoiceLineItemList{Data: []*stripe.InvoiceLineItem{line}},
				Parent: &stripe.InvoiceParent{SubscriptionDetails: &stripe.InvoiceParentSubscriptionDetails{
					Subscription: &stripe.Subscription{ID: "sub_1", TrialEnd: trialEnd.Unix()},
				}},
			}, StripeSubscription{ID: "sub_1", Plan: PlanTeam})
			require.NoError(t, err)
			assert.Equal(t, month, paid.Credits)
			assert.Equal(t, tc.afterTrial, paid.AfterTrial)
			assert.Equal(t, tc.first, paid.First)
		})
	}
}

// Stripe returns the first 10 lines with an invoice. An invoice that somebody changed in
// Stripe can have more, and the line of the period can be the last.
func TestPaidCredits_OfAnInvoiceWithManyLines(t *testing.T) {
	p := newPaying(t)
	inv := p.Get("in_first")
	lines := inv["lines"].(stripetest.Object)
	extra := stripetest.Object{"object": "line_item", "amount": 100, "currency": "usd", "quantity": 1}
	lines["data"] = append(slices.Repeat([]any{extra}, 130), lines["data"].([]any)...)
	p.Update("in_first", inv)

	paid, err := p.client.PaidCredits(t.Context(), "in_first")
	require.NoError(t, err)
	assert.Equal(t, month, paid.Credits)
	assert.True(t, p.end.Equal(paid.Until))

	// Without the other lines there are no credits, and Stripe sends the event again.
	p.Fail("GET /v1/invoices/in_first/lines", stripetest.Failure{Status: http.StatusInternalServerError, Type: "api_error", Message: "try again"})
	_, err = p.client.PaidCredits(t.Context(), "in_first")
	require.ErrorContains(t, err, "read the lines of an invoice")
	require.Error(t, p.handler.dispatch(t.Context(), p.first))

	_, err = paidCreditsOf(&stripe.Invoice{ID: "in_1", Lines: &stripe.InvoiceLineItemList{HasMore: true}}, StripeSubscription{})
	require.ErrorContains(t, err, "invoice in_1 has more lines")
}

// paying is a workspace on Team, half of whose paid month is over,
// with a real store and Stripe's account in memory.
type paying struct {
	*stripetest.Server
	client  *StripeClient
	store   *PgBillingStore
	handler *WebhookHandler
	ws      string
	// start and end are the paid month, which started 15 days ago.
	start, end time.Time
	// added counts how often the work that waits for credits was started.
	added int
	// first is the event of the first payment.
	first stripe.Event
}

func newPaying(t *testing.T) *paying {
	t.Helper()
	p := payingIn(t, newCreditTestStore(t), "ws-1")
	p.deliver(t, p.first)
	p.added = 0
	return p
}

// payingIn is a workspace whose first payment has not arrived.
func payingIn(t *testing.T, store *PgBillingStore, ws string) *paying {
	t.Helper()
	srv := stripetest.New()
	t.Cleanup(srv.Close)
	start := time.Now().Truncate(time.Second).UTC().Add(-15 * day)
	p := &paying{
		Server: srv, client: NewStripeClient("sk_test_1", WithStripeAPI(srv.URL)), store: store,
		ws: ws, start: start, end: stripetest.MonthAfter(start, start),
	}
	srv.AddPrice("price_team", "team", 4900)
	srv.Create("customers", stripetest.Object{"id": "cus_" + ws})
	srv.AddCard("cus_"+ws, "visa", "4242", stripetest.CardWorks)
	p.subscribe("sub_1", "in_first")

	require.NoError(t, p.store.UpsertSubscription(t.Context(), &Subscription{
		WorkspaceID: ws, Plan: PlanTeam, Status: "active", StripeCustomerID: "cus_" + ws, StripeSubscriptionID: "sub_1",
		CurrentPeriodStart: p.start, CurrentPeriodEnd: p.end,
	}))
	p.handler = NewWebhookHandler(p.store, "whsec_test")
	p.handler.SetSubscriptionReader(p.client)
	p.handler.SetCreditsAdded(func(_ context.Context, _ string) { p.added++ })
	p.first = p.event(t, "invoice.paid", "in_first")
	return p
}

// subscribe creates a subscription for the paid month, and its paid invoice.
func (p *paying) subscribe(id, invoiceID string) {
	sub := stripetest.Subscription("cus_"+p.ws, p.ws, "price_team", "team", 1, "active")
	sub["id"], sub["latest_invoice"], sub["billing_cycle_anchor"] = id, invoiceID, p.start.Unix()
	item := sub["items"].(stripetest.Object)["data"].([]any)[0].(stripetest.Object)
	item["current_period_start"], item["current_period_end"] = p.start.Unix(), p.end.Unix()
	p.Create("subscriptions", sub)
	p.Create("invoices", stripetest.Object{
		"id": invoiceID, "object": "invoice", "customer": "cus_" + p.ws, "status": "paid", "currency": "usd", "amount_paid": 4900,
		"parent": stripetest.Object{"type": "subscription_details", "subscription_details": stripetest.Object{
			"subscription": id, "metadata": stripetest.Object{"workspace_id": p.ws},
		}},
		"lines": stripetest.Object{"object": "list", "data": []any{stripetest.Object{
			"object": "line_item", "amount": 4900, "currency": "usd", "quantity": 1,
			"period": stripetest.Object{"start": p.start.Unix(), "end": p.end.Unix()},
			"parent": stripetest.Object{"type": "subscription_item_details", "subscription_item_details": stripetest.Object{"subscription": id, "proration": false}},
		}}},
	})
}

// nameOf is the name of a workspace for an order of events.
func nameOf(order []int) string {
	return "ws-" + strings.Trim(strings.ReplaceAll(fmt.Sprint(order), " ", ""), "[]")
}

func (p *paying) latestInvoice() string { return p.Get("sub_1")["latest_invoice"].(string) }

// event is an event of Stripe about an object as it is now.
func (p *paying) event(t *testing.T, kind stripe.EventType, id string) stripe.Event {
	t.Helper()
	raw, err := json.Marshal(p.Get(id))
	require.NoError(t, err)
	return stripe.Event{Type: kind, Data: &stripe.EventData{Raw: raw}}
}

func (p *paying) deliver(t *testing.T, events ...stripe.Event) {
	t.Helper()
	for _, e := range events {
		require.NoError(t, p.handler.dispatch(t.Context(), e), "%s", e.Type)
	}
}

// credits are the credits of the workspace's plan that apply now, and 0 without any.
func (p *paying) credits(t *testing.T) int64 {
	t.Helper()
	alloc, err := EnsureMonthlyAllocation(t.Context(), p.store, p.ws, PlanTeam)
	require.NoError(t, err)
	if alloc == nil {
		return 0
	}
	return alloc.CreditsTotal
}

func (p *paying) balance(t *testing.T) int64 {
	t.Helper()
	balance, err := p.store.CheckCredits(t.Context(), p.ws)
	require.NoError(t, err)
	return balance
}

// periods returns the credits of each paid period, from the first to the last.
func (p *paying) periods(t *testing.T, subscriptionID string) []int64 {
	t.Helper()
	rows, err := p.store.db.QueryContext(t.Context(),
		`SELECT credits_total FROM credit_allocations
		 WHERE workspace_id = $1 AND source = 'payment' AND stripe_subscription_id = $2 ORDER BY week_end`, p.ws, subscriptionID)
	require.NoError(t, err)
	defer rows.Close()
	var totals []int64
	for rows.Next() {
		var n int64
		require.NoError(t, rows.Scan(&n))
		totals = append(totals, n)
	}
	require.NoError(t, rows.Err())
	return totals
}

// Somebody can change a subscription in Stripe in the middle of a month. The credits of
// the month stay as they are, and the ones that wait for credits are not started.
func TestChangeInStripe_GivesNoCredits(t *testing.T) {
	p := newPaying(t)
	half := p.start.Add(15 * day)
	line := func(amount int) stripetest.Object {
		return stripetest.Object{
			"object": "line_item", "amount": amount, "currency": "usd", "quantity": 1,
			"period": stripetest.Object{"start": half.Unix(), "end": p.end.Unix()},
			"parent": stripetest.Object{"type": "subscription_item_details", "subscription_item_details": stripetest.Object{"subscription": "sub_1", "proration": true}},
		}
	}
	inv := p.Get("in_first")
	inv["id"], inv["lines"] = "in_change", stripetest.Object{"object": "list", "data": []any{line(-2450), line(4900)}}
	p.Create("invoices", inv)

	p.deliver(t, p.event(t, "invoice.paid", "in_change"))
	assert.Equal(t, month, p.balance(t))
	assert.Zero(t, p.added)
}

// An invoice that is not paid gives no credits.
func TestPaidCredits_NotPaid(t *testing.T) {
	p := newPaying(t)
	p.Renew("sub_1", stripetest.CardWorks)
	invoice := p.latestInvoice()
	p.Update(invoice, stripetest.Object{"status": "open"})

	paid, err := p.client.PaidCredits(t.Context(), invoice)

	require.NoError(t, err)
	assert.Equal(t, PaidCredits{InvoiceID: invoice, WorkspaceID: "ws-1", SubscriptionID: "sub_1", Plan: PlanTeam}, paid)
	p.deliver(t, p.event(t, "customer.subscription.updated", "sub_1"))
	assert.Equal(t, month, p.credits(t))
}

// The credits of each payment are for its own period, and the present ones are those of
// the latest: in each order of Stripe's events, and with each of them twice. An event of
// an earlier period that arrives late changes nothing in the present one.
func TestPayments_InEveryOrder(t *testing.T) {
	store := newCreditTestStore(t)
	for order := range permutations(3) {
		p := payingIn(t, store, nameOf(order))
		events := []stripe.Event{p.first, p.event(t, "customer.subscription.updated", "sub_1")}
		p.Renew("sub_1", stripetest.CardWorks)
		events = append(events, p.event(t, "invoice.paid", p.latestInvoice()))

		for _, i := range order {
			p.deliver(t, events[i], events[i])
			require.Equal(t, month, p.balance(t), "order %v after %d", order, i)
		}

		assert.Equal(t, []int64{month, month}, p.periods(t, "sub_1"), "order %v", order)
		alloc, err := store.GetCurrentAllocation(t.Context(), p.ws)
		require.NoError(t, err)
		assert.True(t, p.end.Equal(alloc.PeriodStart), "order %v: %s", order, alloc.PeriodStart)
		assert.True(t, stripetest.MonthAfter(p.end, p.start).Equal(alloc.PeriodEnd), "order %v: %s", order, alloc.PeriodEnd)
	}
}

// The same with the end of the subscription, in every order. Its credits end with it,
// and what the workspace bought stays. The payments of a new subscription give credits
// again, and a late event of the ended one does not.
func TestPayments_InEveryOrderWithTheEnd(t *testing.T) {
	store := newCreditTestStore(t)
	for order := range permutations(4) {
		p := payingIn(t, store, nameOf(order))
		grant(t, store, p.ws, 500, SourcePurchased)
		events := []stripe.Event{p.first, p.event(t, "customer.subscription.updated", "sub_1")}
		p.Renew("sub_1", stripetest.CardWorks)
		events = append(events, p.event(t, "invoice.paid", p.latestInvoice()))
		p.Update("sub_1", stripetest.Object{"status": "canceled"})
		events = append(events, p.event(t, "customer.subscription.deleted", "sub_1"))

		for _, i := range order {
			p.deliver(t, events[i])
		}
		sub, err := store.GetSubscription(t.Context(), p.ws)
		require.NoError(t, err)
		require.Equal(t, PlanNone, sub.Plan, "order %v", order)
		require.Equal(t, int64(500), p.balance(t), "order %v", order)
		require.Equal(t, []int64{month, month}, p.periods(t, "sub_1"), "order %v", order)

		p.start = p.start.Add(time.Hour)
		p.subscribe("sub_2", "in_new")
		p.deliver(t, p.event(t, "invoice.paid", "in_new"), p.event(t, "customer.subscription.created", "sub_2"))
		for _, i := range order {
			p.deliver(t, events[i])
		}
		require.Equal(t, month+500, p.balance(t), "order %v", order)
	}
}

// Without access to Stripe's API, the events have the lines of an invoice, and the
// order of the payments does not matter either.
func TestPayments_FromTheEventsOnly(t *testing.T) {
	store := newCreditTestStore(t)
	for order := range permutations(2) {
		p := payingIn(t, store, nameOf(order))
		p.handler.SetSubscriptionReader(nil)
		events := []stripe.Event{p.first}
		p.Renew("sub_1", stripetest.CardWorks)
		events = append(events, p.event(t, "invoice.paid", p.latestInvoice()))
		for _, i := range order {
			p.deliver(t, events[i], events[i])
		}
		assert.Equal(t, month, p.balance(t), "order %v", order)
		assert.Len(t, p.periods(t, "sub_1"), 2, "order %v", order)
	}
}

// Two servers can receive the events at the same time. Another invoice for the same
// period gives nothing more.
func TestGrantPaidCredits_AtTheSameTime(t *testing.T) {
	p := payingIn(t, newCreditTestStore(t), "ws-1")
	paid := PaidCredits{InvoiceID: "in_first", WorkspaceID: "ws-1", SubscriptionID: "sub_1", From: p.start, Until: p.end, Credits: month}
	another := paid
	another.InvoiceID, another.From = "in_another", p.start.Add(day)
	var wg sync.WaitGroup
	granted := make([]bool, 16)
	for i := range granted {
		wg.Go(func() {
			ok, err := p.store.GrantPaidCredits(t.Context(), []PaidCredits{paid, another}[i%2])
			assert.NoError(t, err)
			granted[i] = ok
		})
	}
	wg.Wait()

	count := 0
	for _, g := range granted {
		if g {
			count++
		}
	}
	assert.Equal(t, 1, count)
	assert.Equal(t, month, p.credits(t))
	assert.Equal(t, []int64{month}, p.periods(t, "sub_1"))
}

func TestGrantPaidCredits_NeedsAnInvoiceAndAPeriod(t *testing.T) {
	store := newCreditTestStore(t)
	now := time.Now()
	for name, paid := range map[string]PaidCredits{
		"no invoice":      {WorkspaceID: "ws", SubscriptionID: "sub_1", From: now, Until: now.Add(time.Hour), Credits: 1},
		"no subscription": {WorkspaceID: "ws", InvoiceID: "in_1", From: now, Until: now.Add(time.Hour), Credits: 1},
		"no period":       {WorkspaceID: "ws", InvoiceID: "in_1", SubscriptionID: "sub_1", Credits: 1},
	} {
		_, err := store.GrantPaidCredits(t.Context(), paid)
		require.Error(t, err, name)
	}
}

// Stripe sets a subscription to active, with its new period, before it takes the
// payment. The credits of the period before stay until the payment is there, also when
// the card is rejected at first.
func TestRenewal_GivesCreditsWithThePayment(t *testing.T) {
	p := newPaying(t)
	require.NoError(t, p.store.DeductCredits(t.Context(), "ws-1", 1_000_000, "ai_translation", "job-1"))
	updated := func() stripe.Event { return p.event(t, "customer.subscription.updated", "sub_1") }

	p.Renew("sub_1", stripetest.CardDeclined)
	p.Update("sub_1", stripetest.Object{"status": "active"})
	p.deliver(t, updated())
	assert.Equal(t, month-1_000_000, p.balance(t), "active, and not paid")

	p.Update("sub_1", stripetest.Object{"status": "past_due"})
	p.deliver(t, updated(), p.event(t, "invoice.payment_failed", p.latestInvoice()))
	assert.Equal(t, month-1_000_000, p.balance(t), "the payment is due")
	require.NoError(t, p.store.DeductCredits(t.Context(), "ws-1", month-500_000, "ai_translation", "job-2"))
	assert.Equal(t, int64(-500_000), p.balance(t))
	assert.Zero(t, p.added)

	p.Update(p.latestInvoice(), stripetest.Object{"status": "paid"})
	p.Update("sub_1", stripetest.Object{"status": "active"})
	p.deliver(t, p.event(t, "invoice.paid", p.latestInvoice()), updated())
	assert.Equal(t, month, p.balance(t), "the new period starts with its own credits")
	assert.Equal(t, 1, p.added)
}

// A trial with a card has the credits of the trial only. The first payment adds those of
// the plan, and the rest of the trial's stays.
func TestTrialWithACard_GetsCreditsWithTheFirstPayment(t *testing.T) {
	p := payingIn(t, newCreditTestStore(t), "ws-1")
	_, err := p.store.GrantTrialCredits(t.Context(), "ws-1", 500_000)
	require.NoError(t, err)
	p.Update("sub_1", stripetest.Object{"status": "trialing"})
	p.Update("in_first", stripetest.Object{"amount_paid": 0, "lines": stripetest.Object{"object": "list", "data": []any{stripetest.Object{
		"object": "line_item", "amount": 0, "currency": "usd", "quantity": 1,
		"period": stripetest.Object{"start": p.start.Unix(), "end": p.end.Unix()},
		"parent": stripetest.Object{"type": "subscription_item_details", "subscription_item_details": stripetest.Object{"subscription": "sub_1", "proration": false}},
	}}}})
	p.deliver(t, p.event(t, "invoice.paid", "in_first"), p.event(t, "customer.subscription.updated", "sub_1"))
	assert.Equal(t, int64(500_000), p.balance(t))
	assert.Zero(t, p.credits(t))
	assert.Empty(t, p.periods(t, "sub_1"))

	p.Renew("sub_1", stripetest.CardWorks)
	p.Update("sub_1", stripetest.Object{"status": "active"})
	p.deliver(t, p.event(t, "customer.subscription.updated", "sub_1"), p.event(t, "invoice.paid", p.latestInvoice()))
	assert.Equal(t, month+500_000, p.balance(t))
}

// The invoice can come before the subscription is known here. Its credits apply when the
// subscription does, and the work that waits for credits starts then.
func TestFirstPayment_BeforeItsSubscription(t *testing.T) {
	p := payingIn(t, newCreditTestStore(t), "ws-1")
	require.NoError(t, p.store.UpsertSubscription(t.Context(), &Subscription{WorkspaceID: "ws-1", Plan: PlanNone, Status: "canceled"}))

	_, err := p.store.GrantTrialCredits(t.Context(), "ws-1", 0)
	require.NoError(t, err)
	p.deliver(t, p.first)
	assert.Zero(t, p.balance(t))
	p.added = 0
	p.deliver(t, p.event(t, "customer.subscription.created", "sub_1"))
	assert.Equal(t, month, p.balance(t))
	assert.Equal(t, 1, p.added)
	p.deliver(t, p.event(t, "customer.subscription.updated", "sub_1"))
	assert.Equal(t, 1, p.added)
}

// The credits stay after a cancellation until the subscription ends.
func TestCancellation_KeepsTheCreditsUntilTheEnd(t *testing.T) {
	p := newPaying(t)
	p.Update("sub_1", stripetest.Object{"cancel_at_period_end": true, "cancel_at": p.end.Unix()})
	p.deliver(t, p.event(t, "customer.subscription.updated", "sub_1"))
	assert.Equal(t, month, p.balance(t))

	dates, err := ReadCreditDates(t.Context(), p.store, "ws-1", PlanNone, time.Now())
	require.NoError(t, err)
	assert.True(t, p.start.Equal(dates.From))
	assert.Nil(t, dates.Next)
	require.NotNil(t, dates.Until)
	assert.True(t, p.end.Equal(*dates.Until))
}

func TestCreditDatesOf(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	first, feb := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	from, to := time.Date(2027, 1, 7, 9, 0, 0, 0, time.UTC), time.Date(2027, 2, 7, 9, 0, 0, 0, time.UTC)
	paid := &CreditAllocation{Source: SourcePayment, PeriodStart: from, PeriodEnd: to}
	month := &CreditAllocation{Source: SourcePlan, PeriodStart: first, PeriodEnd: feb}
	stripeSub := func(status string, cancelAt *time.Time) *Subscription {
		return &Subscription{Plan: PlanTeam, Status: status, StripeSubscriptionID: "sub_1", CurrentPeriodStart: from, CurrentPeriodEnd: to, CancelAt: cancelAt}
	}
	for name, tc := range map[string]struct {
		sub   *Subscription
		alloc *CreditAllocation
		want  CreditDates
	}{
		"a paid subscription":              {stripeSub("active", nil), paid, CreditDates{From: from, Next: &to}},
		"a cancelled one":                  {stripeSub("active", &to), paid, CreditDates{From: from, Until: &to}},
		"a payment is due":                 {stripeSub("past_due", nil), paid, CreditDates{From: from}},
		"a trial with a card":              {stripeSub("trialing", nil), nil, CreditDates{From: first, Next: &to}},
		"a cancelled trial with a card":    {stripeSub("trialing", &to), nil, CreditDates{From: first}},
		"the first payment is on its way":  {stripeSub("active", nil), nil, CreditDates{From: first}},
		"a trial without a card":           {&Subscription{Plan: PlanTeam, Status: "trialing"}, nil, CreditDates{From: first}},
		"no plan":                          {&Subscription{Plan: PlanNone, Status: "canceled"}, nil, CreditDates{From: first}},
		"Team that was given":              {&Subscription{Plan: PlanTeam, Status: "active"}, month, CreditDates{From: first, Next: &feb}},
		"Enterprise":                       {&Subscription{Plan: PlanEnterprise, Status: "active"}, month, CreditDates{From: first, Next: &feb}},
		"Enterprise beside a subscription": {&Subscription{Plan: PlanEnterprise, Status: "active", StripeSubscriptionID: "sub_1"}, month, CreditDates{From: first, Next: &feb}},
		"no record, with a month":          {nil, month, CreditDates{From: first, Next: &feb}},
		"no record":                        {nil, nil, CreditDates{From: first}},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, tc.want, CreditDatesOf(tc.sub, tc.alloc, now)) })
	}
}
