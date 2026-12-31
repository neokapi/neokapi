package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

const seatDay = 24 * time.Hour

func seatLine(amount, quantity int64, start, end time.Time, proration bool) *stripe.InvoiceLineItem {
	return &stripe.InvoiceLineItem{
		Amount: amount, Quantity: quantity,
		Period: &stripe.Period{Start: start.Unix(), End: end.Unix()},
		Parent: &stripe.InvoiceLineItemParent{SubscriptionItemDetails: &stripe.InvoiceLineItemParentSubscriptionItemDetails{Proration: proration}},
	}
}

func TestCreditsOfLines(t *testing.T) {
	from := time.Date(2027, 6, 10, 9, 0, 0, 0, time.UTC)
	to := from.Add(30 * seatDay)
	half := from.Add(15 * seatDay)
	later := to.AddDate(0, 1, 0)

	for name, tc := range map[string]struct {
		lines []*stripe.InvoiceLineItem
		want  PaidCredits
	}{
		"a payment": {[]*stripe.InvoiceLineItem{seatLine(4000, 2, from, to, false)}, PaidCredits{From: from, Until: to, Period: 6_000_000}},
		"a second seat with 15 of 30 days left": {[]*stripe.InvoiceLineItem{
			seatLine(-1000, 1, half, to, true), seatLine(2000, 2, half, to, true),
		}, PaidCredits{From: from, Until: to, Seats: 1_500_000}},
		"three more seats with 10 of 30 days left": {[]*stripe.InvoiceLineItem{
			seatLine(-1333, 2, from.Add(20*seatDay), to, true), seatLine(3333, 5, from.Add(20*seatDay), to, true),
		}, PaidCredits{From: from, Until: to, Seats: 3_000_000}},
		"a seat on the first moment of the period": {[]*stripe.InvoiceLineItem{
			seatLine(-2000, 1, from, to, true), seatLine(4000, 2, from, to, true),
		}, PaidCredits{From: from, Until: to, Seats: 3_000_000}},
		"a renewal with a seat of the period before": {[]*stripe.InvoiceLineItem{
			seatLine(4000, 2, to, later, false),
			seatLine(-1000, 1, half, to, true), seatLine(2000, 2, half, to, true),
		}, PaidCredits{From: to, Until: later, Period: 6_000_000, Seats: 1_500_000}},
		"fewer seats": {[]*stripe.InvoiceLineItem{
			seatLine(-2000, 2, half, to, true), seatLine(1000, 1, half, to, true),
		}, PaidCredits{From: from, Until: to}},
		"a trial": {[]*stripe.InvoiceLineItem{seatLine(0, 2, half, to, false)}, PaidCredits{}},
		"a second seat in a trial": {[]*stripe.InvoiceLineItem{
			seatLine(0, 1, half, to, true), seatLine(0, 2, half, to, true),
		}, PaidCredits{}},
		"a year gives the credits of one month": {[]*stripe.InvoiceLineItem{
			seatLine(20000, 1, from, from.AddDate(1, 0, 0), false),
		}, PaidCredits{From: from, Until: from.AddDate(1, 0, 0), Period: 3_000_000}},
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
	to := from.Add(30 * seatDay)
	inv := &stripe.Invoice{
		ID: "in_1", Status: stripe.InvoiceStatusPaid, Subtotal: 2000, Total: 0, AmountPaid: 0,
		Lines: &stripe.InvoiceLineItemList{Data: []*stripe.InvoiceLineItem{seatLine(2000, 1, from, to, false)}},
	}
	paid, err := paidCreditsOf(inv)
	require.NoError(t, err)
	assert.Equal(t, PaidCredits{InvoiceID: "in_1", From: from, Until: to, Period: 3_000_000}, paid)
	inv.Status = stripe.InvoiceStatusOpen
	paid, err = paidCreditsOf(inv)
	require.NoError(t, err)
	assert.Equal(t, PaidCredits{InvoiceID: "in_1"}, paid)
}

// The first payment after a trial starts the days for a withdrawal again, also when
// somebody ends the trial early in Stripe. Its period then starts a second after the trial.
func TestPaidCredits_FirstAfterATrial(t *testing.T) {
	trialEnd := time.Date(2027, 1, 14, 9, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		from   time.Time
		reason stripe.InvoiceBillingReason
		first  bool
	}{
		"the trial ends by itself": {trialEnd, stripe.InvoiceBillingReasonSubscriptionCycle, true},
		"somebody ends it early":   {trialEnd.Add(time.Second), stripe.InvoiceBillingReasonSubscriptionUpdate, true},
		"the renewal after it":     {trialEnd.AddDate(0, 1, 0), stripe.InvoiceBillingReasonSubscriptionCycle, false},
		"a payment before its end": {trialEnd.Add(-time.Hour), stripe.InvoiceBillingReasonSubscriptionUpdate, false},
	} {
		t.Run(name, func(t *testing.T) {
			line := seatLine(2000, 1, tc.from, tc.from.AddDate(0, 1, 0), false)
			paid, err := paidCreditsOf(&stripe.Invoice{
				ID: "in_1", Status: stripe.InvoiceStatusPaid, BillingReason: tc.reason,
				Lines: &stripe.InvoiceLineItemList{Data: []*stripe.InvoiceLineItem{line}},
				Parent: &stripe.InvoiceParent{SubscriptionDetails: &stripe.InvoiceParentSubscriptionDetails{
					Subscription: &stripe.Subscription{ID: "sub_1", TrialEnd: trialEnd.Unix()},
				}},
			})
			require.NoError(t, err)
			assert.Equal(t, int64(3_000_000), paid.Period)
			assert.Equal(t, tc.first, paid.AfterTrial)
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
	assert.Equal(t, int64(3_000_000), paid.Period)
	assert.True(t, p.end.Equal(paid.Until))

	// Without the other lines there are no credits, and Stripe sends the event again.
	p.Fail("GET /v1/invoices/in_first/lines", stripetest.Failure{Status: http.StatusInternalServerError, Type: "api_error", Message: "try again"})
	_, err = p.client.PaidCredits(t.Context(), "in_first")
	require.ErrorContains(t, err, "read the lines of an invoice")
	require.Error(t, p.handler.dispatch(t.Context(), p.first))

	_, err = paidCreditsOf(&stripe.Invoice{ID: "in_1", Lines: &stripe.InvoiceLineItemList{HasMore: true}})
	require.ErrorContains(t, err, "invoice in_1 has more lines")
}

// paying is a workspace on Team with one seat, half of whose paid month is over,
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
	start := time.Now().Truncate(time.Second).UTC().Add(-15 * seatDay)
	p := &paying{
		Server: srv, client: NewStripeClient("sk_test_1", WithStripeAPI(srv.URL)), store: store,
		ws: ws, start: start, end: stripetest.MonthAfter(start, start),
	}
	srv.AddPrice("price_team", "team", 2000)
	srv.Create("customers", stripetest.Object{"id": "cus_" + ws})
	srv.AddCard("cus_"+ws, "visa", "4242", stripetest.CardWorks)
	p.subscribe("sub_1", "in_first")

	require.NoError(t, p.store.UpsertSubscription(t.Context(), &Subscription{
		WorkspaceID: ws, Plan: PlanTeam, Status: "active", SeatCount: 1, StripeCustomerID: "cus_" + ws, StripeSubscriptionID: "sub_1",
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
		"id": invoiceID, "object": "invoice", "customer": "cus_" + p.ws, "status": "paid", "currency": "usd", "amount_paid": 2000,
		"parent": stripetest.Object{"type": "subscription_details", "subscription_details": stripetest.Object{
			"subscription": id, "metadata": stripetest.Object{"workspace_id": p.ws},
		}},
		"lines": stripetest.Object{"object": "list", "data": []any{stripetest.Object{
			"object": "line_item", "amount": 2000, "currency": "usd", "quantity": 1,
			"period": stripetest.Object{"start": p.start.Unix(), "end": p.end.Unix()},
			"parent": stripetest.Object{"type": "subscription_item_details", "subscription_item_details": stripetest.Object{"subscription": id, "proration": false}},
		}}},
	})
}

// addSeats pays for a number of seats after 15 days of the month, and returns the id of
// the invoice and the credits that the owner saw before the payment.
func (p *paying) addSeats(t *testing.T, seats int) (invoiceID string, credits int64) {
	t.Helper()
	req := ChangeRequest{SubscriptionID: "sub_1", Plan: PlanTeam, PriceID: "price_team", Seats: seats}
	before := int(firstSeats(p.Get("sub_1")))
	preview, err := p.client.PreviewChange(t.Context(), req)
	require.NoError(t, err)
	half := int64(seats-before) * TeamCreditsPerEditor / 2
	require.InDelta(t, half, preview.CreditsNow, float64(half)/14, "about half of the month is left")
	req.DueNow, req.ProrationDate = preview.DueNow, time.Unix(preview.ProrationDate, 0)
	outcome, err := p.client.ChangePlan(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, PaymentDone, outcome.Status)
	return p.latestInvoice(), preview.CreditsNow
}

func firstSeats(sub stripetest.Object) int64 {
	raw, _ := json.Marshal(sub["items"].(stripetest.Object)["data"].([]any)[0].(stripetest.Object)["quantity"])
	n, _ := strconv.ParseInt(string(raw), 10, 64)
	return n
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

// Added seats give their credits when they are paid, in the same proportion as
// the price, and once: in each order of Stripe's events, with each of them twice,
// and with the browser before or after them.
func TestAddedSeats_GiveTheirCreditsOnce(t *testing.T) {
	store := newCreditTestStore(t)
	for order := range permutations(3) {
		p := payingIn(t, store, nameOf(order))
		p.deliver(t, p.first)
		require.Equal(t, int64(3_000_000), p.credits(t))
		p.added = 0
		invoice, more := p.addSeats(t, 3)
		paid, updated := p.event(t, "invoice.paid", invoice), p.event(t, "customer.subscription.updated", "sub_1")
		steps := []func(){
			func() { require.NoError(t, p.handler.Sync(t.Context(), p.ws, "sub_1")) },
			func() { p.deliver(t, paid) },
			func() { p.deliver(t, updated) },
		}
		for _, i := range order {
			steps[i]()
			steps[i]()
		}
		assert.Equal(t, 3_000_000+more, p.credits(t), "order %v", order)
		assert.Equal(t, 1, p.added, "order %v: the work that waits for credits starts once", order)
		sub, err := p.store.GetSubscription(t.Context(), p.ws)
		require.NoError(t, err)
		assert.Equal(t, 3, sub.SeatCount, "order %v", order)
	}
}

// The seats added twice in a month give the credits of both invoices.
func TestAddedSeats_TwoInvoices(t *testing.T) {
	p := newPaying(t)
	var more []int64
	for _, seats := range []int{2, 4} {
		invoice, credits := p.addSeats(t, seats)
		more = append(more, credits)
		p.deliver(t, p.event(t, "invoice.paid", invoice), p.event(t, "customer.subscription.updated", "sub_1"))
	}
	assert.Equal(t, 3_000_000+more[0]+more[1], p.credits(t))

	entries, err := p.store.GetLedger(t.Context(), "ws-1", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	require.NoError(t, err)
	added := map[string][]int64{}
	for _, e := range entries {
		added[e.Operation] = append(added[e.Operation], e.Amount)
	}
	assert.ElementsMatch(t, more, added["seats"])
	assert.Equal(t, []int64{3_000_000}, added["payment"])
}

// An invoice that is not paid gives no credits.
func TestAddedSeats_NotPaid(t *testing.T) {
	p := newPaying(t)
	invoice, _ := p.addSeats(t, 2)
	p.Update(invoice, stripetest.Object{"status": "open"})

	paid, err := p.client.PaidCredits(t.Context(), invoice)

	require.NoError(t, err)
	assert.Equal(t, PaidCredits{InvoiceID: invoice, WorkspaceID: "ws-1", SubscriptionID: "sub_1", Plan: PlanTeam}, paid)
	p.deliver(t, p.event(t, "customer.subscription.updated", "sub_1"))
	assert.Equal(t, int64(3_000_000), p.credits(t))
}

// The credits of each payment are for its own period, and the present ones are those of
// the latest: in each order of Stripe's events, and with each of them twice. An event of
// an earlier period that arrives late changes nothing in the present one.
func TestPayments_InEveryOrder(t *testing.T) {
	store := newCreditTestStore(t)
	for order := range permutations(4) {
		p := payingIn(t, store, nameOf(order))
		seats, more := p.addSeats(t, 3)
		events := []stripe.Event{p.first, p.event(t, "invoice.paid", seats), p.event(t, "customer.subscription.updated", "sub_1")}
		p.Renew("sub_1", stripetest.CardWorks)
		events = append(events, p.event(t, "invoice.paid", p.latestInvoice()))

		renewed := false
		for _, i := range order {
			p.deliver(t, events[i], events[i])
			// The last two events are about the renewal: an `updated` event reads the
			// subscription, and so its latest invoice.
			if renewed = renewed || i >= 2; renewed {
				require.Equal(t, int64(9_000_000), p.balance(t), "order %v after %d", order, i)
			}
		}

		assert.Equal(t, []int64{3_000_000 + more, 9_000_000}, p.periods(t, "sub_1"), "order %v", order)
		alloc, err := store.GetCurrentAllocation(t.Context(), p.ws)
		require.NoError(t, err)
		assert.True(t, p.end.Equal(alloc.PeriodStart), "order %v: %s", order, alloc.PeriodStart)
		assert.True(t, stripetest.MonthAfter(p.end, p.start).Equal(alloc.PeriodEnd), "order %v: %s", order, alloc.PeriodEnd)
		first, err := store.db.QueryContext(t.Context(), `SELECT week_start FROM credit_allocations
			WHERE workspace_id = $1 AND source = 'payment' ORDER BY week_end LIMIT 1`, p.ws)
		require.NoError(t, err)
		require.True(t, first.Next())
		var start time.Time
		require.NoError(t, first.Scan(&start))
		require.NoError(t, first.Close())
		assert.True(t, p.start.Equal(start), "order %v: the first period starts with its payment", order)
	}
}

// The same with the end of the subscription, in every order. Its credits end with it,
// and what the workspace bought stays. The payments of a new subscription give credits
// again, and a late event of the ended one does not.
func TestPayments_InEveryOrderWithTheEnd(t *testing.T) {
	store := newCreditTestStore(t)
	for order := range permutations(5) {
		p := payingIn(t, store, nameOf(order))
		grant(t, store, p.ws, 500, SourcePurchased)
		seats, more := p.addSeats(t, 3)
		events := []stripe.Event{p.first, p.event(t, "invoice.paid", seats), p.event(t, "customer.subscription.updated", "sub_1")}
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
		require.Equal(t, []int64{3_000_000 + more, 9_000_000}, p.periods(t, "sub_1"), "order %v", order)

		p.start = p.start.Add(time.Hour)
		p.subscribe("sub_2", "in_new")
		p.deliver(t, p.event(t, "invoice.paid", "in_new"), p.event(t, "customer.subscription.created", "sub_2"))
		for _, i := range order {
			p.deliver(t, events[i])
		}
		require.Equal(t, int64(3_000_500), p.balance(t), "order %v", order)
	}
}

// Without access to Stripe's API, the events have the lines of an invoice, and the
// order of the payments does not matter either.
func TestPayments_FromTheEventsOnly(t *testing.T) {
	store := newCreditTestStore(t)
	for order := range permutations(3) {
		p := payingIn(t, store, nameOf(order))
		p.handler.SetSubscriptionReader(nil)
		seats, _ := p.addSeats(t, 3)
		events := []stripe.Event{p.first, p.event(t, "invoice.paid", seats)}
		p.Renew("sub_1", stripetest.CardWorks)
		events = append(events, p.event(t, "invoice.paid", p.latestInvoice()))
		for _, i := range order {
			p.deliver(t, events[i], events[i])
		}
		assert.Equal(t, int64(9_000_000), p.balance(t), "order %v", order)
		assert.Len(t, p.periods(t, "sub_1"), 2, "order %v", order)
	}
}

// Two servers can receive the events at the same time.
func TestGrantPaidCredits_AtTheSameTime(t *testing.T) {
	p := payingIn(t, newCreditTestStore(t), "ws-1")
	month := PaidCredits{InvoiceID: "in_first", WorkspaceID: "ws-1", SubscriptionID: "sub_1", From: p.start, Until: p.end, Period: 3_000_000}
	seats := PaidCredits{InvoiceID: "in_seats", WorkspaceID: "ws-1", SubscriptionID: "sub_1", From: p.start.Add(seatDay), Until: p.end, Seats: 1_500_000}
	var wg sync.WaitGroup
	granted := make([]bool, 16)
	for i := range granted {
		wg.Go(func() {
			paid := month
			if i%2 == 1 {
				paid = seats
			}
			ok, err := p.store.GrantPaidCredits(t.Context(), paid)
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
	assert.Equal(t, 2, count)
	assert.Equal(t, int64(4_500_000), p.credits(t))
	assert.Equal(t, []int64{4_500_000}, p.periods(t, "sub_1"))
}

// The start of an earlier period follows from the renewals after it, in short months too.
func TestPeriodStartOf(t *testing.T) {
	for day := 1; day <= 31; day++ {
		anchor := time.Date(2027, 1, day, 9, 30, 0, 0, time.UTC)
		ends := []time.Time{anchor}
		for range 14 {
			ends = append(ends, stripetest.MonthAfter(ends[len(ends)-1], anchor))
		}
		for i := 2; i < len(ends); i++ {
			sub := StripeSubscription{PeriodStart: ends[i-1], PeriodEnd: ends[i]}
			assert.Equal(t, ends[i-1], periodStartOf(ends[i], sub))
			assert.Equal(t, ends[i-2], periodStartOf(ends[i-1], sub), "the period before the one that ends on %s", ends[i])
		}
	}
}

func TestGrantPaidCredits_NeedsAnInvoiceAndAPeriod(t *testing.T) {
	store := newCreditTestStore(t)
	now := time.Now()
	for name, paid := range map[string]PaidCredits{
		"no invoice":      {WorkspaceID: "ws", SubscriptionID: "sub_1", From: now, Until: now.Add(time.Hour), Period: 1},
		"no subscription": {WorkspaceID: "ws", InvoiceID: "in_1", From: now, Until: now.Add(time.Hour), Period: 1},
		"no period":       {WorkspaceID: "ws", InvoiceID: "in_1", SubscriptionID: "sub_1", Period: 1},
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
	assert.Equal(t, int64(2_000_000), p.balance(t), "active, and not paid")

	p.Update("sub_1", stripetest.Object{"status": "past_due"})
	p.deliver(t, updated(), p.event(t, "invoice.payment_failed", p.latestInvoice()))
	assert.Equal(t, int64(2_000_000), p.balance(t), "the payment is due")
	require.NoError(t, p.store.DeductCredits(t.Context(), "ws-1", 2_500_000, "ai_translation", "job-2"))
	assert.Equal(t, int64(-500_000), p.balance(t))
	assert.Zero(t, p.added)

	p.Update(p.latestInvoice(), stripetest.Object{"status": "paid"})
	p.Update("sub_1", stripetest.Object{"status": "active"})
	p.deliver(t, p.event(t, "invoice.paid", p.latestInvoice()), updated())
	assert.Equal(t, int64(3_000_000), p.balance(t), "the new period starts with its own credits")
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
	assert.Equal(t, int64(3_500_000), p.balance(t))
}

// The invoice can come before the subscription is known here. Its credits apply when the
// subscription does, and the work that waits for credits starts then.
func TestFirstPayment_BeforeItsSubscription(t *testing.T) {
	p := payingIn(t, newCreditTestStore(t), "ws-1")
	require.NoError(t, p.store.UpsertSubscription(t.Context(), &Subscription{WorkspaceID: "ws-1", Plan: PlanNone, Status: "canceled", SeatCount: 1}))

	_, err := p.store.GrantTrialCredits(t.Context(), "ws-1", 0)
	require.NoError(t, err)
	p.deliver(t, p.first)
	assert.Zero(t, p.balance(t))
	p.added = 0
	p.deliver(t, p.event(t, "customer.subscription.created", "sub_1"))
	assert.Equal(t, int64(3_000_000), p.balance(t))
	assert.Equal(t, 1, p.added)
	p.deliver(t, p.event(t, "customer.subscription.updated", "sub_1"))
	assert.Equal(t, 1, p.added)
}

// The credits stay after a cancellation until the subscription ends.
func TestCancellation_KeepsTheCreditsUntilTheEnd(t *testing.T) {
	p := newPaying(t)
	p.Update("sub_1", stripetest.Object{"cancel_at_period_end": true, "cancel_at": p.end.Unix()})
	p.deliver(t, p.event(t, "customer.subscription.updated", "sub_1"))
	assert.Equal(t, int64(3_000_000), p.balance(t))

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
