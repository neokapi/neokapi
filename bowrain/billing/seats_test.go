package billing

import (
	"context"
	"encoding/json"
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

func TestSeatCredits(t *testing.T) {
	from := time.Date(2027, 6, 10, 9, 0, 0, 0, time.UTC)
	to := from.Add(30 * seatDay)
	half := from.Add(15 * seatDay)

	for name, tc := range map[string]struct {
		lines []*stripe.InvoiceLineItem
		want  int64
	}{
		"a second seat with 15 of 30 days left": {[]*stripe.InvoiceLineItem{
			seatLine(-1000, 1, half, to, true), seatLine(2000, 2, half, to, true),
		}, 1_500_000},
		"three more seats with 10 of 30 days left": {[]*stripe.InvoiceLineItem{
			seatLine(-1333, 2, from.Add(20*seatDay), to, true), seatLine(3333, 5, from.Add(20*seatDay), to, true),
		}, 3_000_000},
		"a seat on the first moment of the period": {[]*stripe.InvoiceLineItem{
			seatLine(-2000, 1, from, to, true), seatLine(4000, 2, from, to, true),
		}, 3_000_000},
		"a renewal": {[]*stripe.InvoiceLineItem{seatLine(4000, 2, from, to, false)}, 0},
		"a renewal with a seat of the period before": {[]*stripe.InvoiceLineItem{
			seatLine(4000, 2, to, to.AddDate(0, 1, 0), false),
			seatLine(-1000, 1, half, to, true), seatLine(2000, 2, half, to, true),
		}, 1_500_000},
		"fewer seats": {[]*stripe.InvoiceLineItem{
			seatLine(-2000, 2, half, to, true), seatLine(1000, 1, half, to, true),
		}, 0},
		"a second editor in a trial": {[]*stripe.InvoiceLineItem{seatLine(0, 2, half, to, false)}, 0},
		"a second editor in a trial, as a change in the middle of it": {[]*stripe.InvoiceLineItem{
			seatLine(0, 1, half, to, true), seatLine(0, 2, half, to, true),
		}, 0},
		"no lines": {nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			inv := &stripe.Invoice{Lines: &stripe.InvoiceLineItemList{Data: tc.lines}}
			assert.Equal(t, tc.want, seatCredits(inv, from, to))
		})
	}
}

// A discount of 100% leaves nothing to pay, and the lines keep their amounts. The
// customer gets the credits of the seat.
func TestSeatCredits_WithAFullDiscount(t *testing.T) {
	from := time.Date(2027, 6, 10, 9, 0, 0, 0, time.UTC)
	to := from.Add(30 * seatDay)
	half := from.Add(15 * seatDay)
	inv := &stripe.Invoice{Subtotal: 1000, Total: 0, AmountPaid: 0, Lines: &stripe.InvoiceLineItemList{Data: []*stripe.InvoiceLineItem{
		seatLine(-1000, 1, half, to, true), seatLine(2000, 2, half, to, true),
	}}}
	assert.Equal(t, int64(1_500_000), seatCredits(inv, from, to))
}

// After a renewal, an invoice from the period before still gives the credits of
// its own days.
func TestSeatCredits_AfterTheRenewal(t *testing.T) {
	from := time.Date(2027, 6, 10, 9, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 1, 0)
	at := from.Add(15 * seatDay)
	inv := &stripe.Invoice{Lines: &stripe.InvoiceLineItemList{Data: []*stripe.InvoiceLineItem{
		seatLine(-1000, 1, at, to, true), seatLine(2000, 2, at, to, true),
	}}}
	assert.Equal(t, seatCredits(inv, from, to), seatCredits(inv, to, to.AddDate(0, 1, 0)))
}

// paying is a workspace on Team with one seat, half of whose paid month is over,
// with a real store and Stripe's account in memory.
type paying struct {
	*stripetest.Server
	client  *StripeClient
	store   *PgBillingStore
	handler *WebhookHandler
	// middle is the middle of the paid month, to the second.
	middle time.Time
	seats  int
	added  int
}

func newPaying(t *testing.T) *paying {
	t.Helper()
	srv := stripetest.New()
	t.Cleanup(srv.Close)
	now := time.Now().Truncate(time.Second)
	srv.AddPrice("price_team", "team", 2000)
	srv.Create("customers", stripetest.Object{"id": "cus_1"})
	srv.AddCard("cus_1", "visa", "4242", stripetest.CardWorks)
	sub := stripetest.Subscription("cus_1", "ws-1", "price_team", "team", 1, "active")
	sub["id"] = "sub_1"
	item := sub["items"].(stripetest.Object)["data"].([]any)[0].(stripetest.Object)
	item["current_period_start"], item["current_period_end"] = now.Add(-15*seatDay).Unix(), now.Add(15*seatDay).Unix()
	srv.Create("subscriptions", sub)

	p := &paying{
		Server: srv, client: NewStripeClient("sk_test_1", WithStripeAPI(srv.URL)), store: newCreditTestStore(t),
		middle: now, seats: 1,
	}
	require.NoError(t, p.store.UpsertSubscription(t.Context(), &Subscription{
		WorkspaceID: "ws-1", Plan: PlanTeam, Status: "active", SeatCount: 1, StripeCustomerID: "cus_1", StripeSubscriptionID: "sub_1",
	}))
	p.handler = NewWebhookHandler(p.store, "whsec_test")
	p.handler.SetSubscriptionReader(p.client)
	p.handler.SetCreditsAdded(func(_ context.Context, _ string) { p.added++ })
	return p
}

// addSeats pays for a number of seats in the middle of the month, and returns the
// id of the invoice.
func (p *paying) addSeats(t *testing.T, seats int) string {
	t.Helper()
	outcome, err := p.client.ChangePlan(t.Context(), ChangeRequest{
		SubscriptionID: "sub_1", Plan: PlanTeam, PriceID: "price_team", Seats: seats,
		DueNow: int64(1000 * (seats - p.seats)), ProrationDate: p.middle,
	})
	require.NoError(t, err)
	p.seats = seats
	require.Equal(t, PaymentDone, outcome.Status)
	return p.Get("sub_1")["latest_invoice"].(string)
}

func (p *paying) credits(t *testing.T) int64 {
	t.Helper()
	alloc, err := EnsureMonthlyAllocation(t.Context(), p.store, "ws-1", PlanTeam)
	require.NoError(t, err)
	return alloc.CreditsTotal
}

func (p *paying) events(t *testing.T, invoiceID string) []stripe.Event {
	t.Helper()
	var events []stripe.Event
	for _, e := range []struct {
		kind stripe.EventType
		id   string
	}{{"invoice.paid", invoiceID}, {"customer.subscription.updated", "sub_1"}} {
		raw, err := json.Marshal(p.Get(e.id))
		require.NoError(t, err)
		events = append(events, stripe.Event{Type: e.kind, Data: &stripe.EventData{Raw: raw}})
	}
	return events
}

// Added seats give their credits when they are paid, in the same proportion as
// the price, and once: in each order of Stripe's events, with each of them twice,
// and with the browser before or after them.
func TestAddedSeats_GiveTheirCreditsOnce(t *testing.T) {
	browser := func(t *testing.T, p *paying) { require.NoError(t, p.handler.Sync(t.Context(), "ws-1", "sub_1")) }
	deliver := func(i int) func(*testing.T, *paying) {
		return func(t *testing.T, p *paying) {
			event := p.events(t, p.Get("sub_1")["latest_invoice"].(string))[i]
			require.NoError(t, p.handler.dispatch(t.Context(), event))
		}
	}
	steps := []func(*testing.T, *paying){browser, deliver(0), deliver(1)}

	for order := range permutations(len(steps)) {
		p := newPaying(t)
		require.Equal(t, int64(3_000_000), p.credits(t))
		p.addSeats(t, 3)
		for _, i := range order {
			steps[i](t, p)
			steps[i](t, p)
		}
		assert.Equal(t, int64(6_000_000), p.credits(t), "order %v: 3M, and half of the month for two seats", order)
		assert.Equal(t, 1, p.added, "order %v: the work that waits for credits starts once", order)
		sub, err := p.store.GetSubscription(t.Context(), "ws-1")
		require.NoError(t, err)
		assert.Equal(t, 3, sub.SeatCount, "order %v", order)
	}
}

// The first request of a month can come after the seats were added. The allowance
// is then for the seats before the change, and the invoice adds the others.
func TestAddedSeats_BeforeTheAllowanceOfTheMonth(t *testing.T) {
	p := newPaying(t)
	invoice := p.addSeats(t, 2)
	for _, event := range p.events(t, invoice) {
		require.NoError(t, p.handler.dispatch(t.Context(), event))
	}
	assert.Equal(t, int64(4_500_000), p.credits(t))
}

// The seats added twice in a month give the credits of both invoices.
func TestAddedSeats_TwoInvoices(t *testing.T) {
	p := newPaying(t)
	for _, seats := range []int{2, 4} {
		invoice := p.addSeats(t, seats)
		for _, event := range p.events(t, invoice) {
			require.NoError(t, p.handler.dispatch(t.Context(), event))
		}
	}
	assert.Equal(t, int64(3_000_000+1_500_000+3_000_000), p.credits(t))

	entries, err := p.store.GetLedger(t.Context(), "ws-1", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	require.NoError(t, err)
	var seats []int64
	for _, e := range entries {
		if e.Operation == "seats" {
			seats = append(seats, e.Amount)
		}
	}
	assert.ElementsMatch(t, []int64{1_500_000, 3_000_000}, seats)
}

// An invoice that is not paid gives no credits.
func TestAddedSeats_NotPaid(t *testing.T) {
	p := newPaying(t)
	invoice := p.addSeats(t, 2)
	p.Update(invoice, stripetest.Object{"status": "open"})

	payment, err := p.client.SeatPayment(t.Context(), invoice)

	require.NoError(t, err)
	assert.Equal(t, SeatPayment{InvoiceID: invoice, WorkspaceID: "ws-1"}, payment)
}

// Two servers can receive the event at the same time.
func TestGrantSeatCredits_AtTheSameTime(t *testing.T) {
	p := newPaying(t)
	require.Equal(t, int64(3_000_000), p.credits(t))
	var wg sync.WaitGroup
	granted := make([]bool, 8)
	for i := range granted {
		wg.Go(func() {
			ok, err := p.store.GrantSeatCredits(t.Context(), "ws-1", 1_500_000, "in_1")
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
	assert.Equal(t, int64(4_500_000), p.credits(t))
}

// The allowance of a month is for the seats of that month.
func TestMonthlyAllocation_IsForTheSeats(t *testing.T) {
	p := newPaying(t)
	require.NoError(t, p.store.UpsertSubscription(t.Context(), &Subscription{
		WorkspaceID: "ws-1", Plan: PlanTeam, Status: "active", SeatCount: 7, StripeCustomerID: "cus_1", StripeSubscriptionID: "sub_1",
	}))
	assert.Equal(t, int64(21_000_000), p.credits(t))
}
