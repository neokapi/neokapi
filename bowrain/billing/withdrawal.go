package billing

import (
	"context"
	"fmt"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// Withdrawal is what a customer gets back for a purchase.
type Withdrawal struct {
	// Seats is the number of seats of a subscription, or the number that was added.
	Seats int
	// Paid is what the customer paid for the purchase and has not got back, with its VAT,
	// in the smallest unit of Currency. Amount is the part of it that they get back.
	Paid, Amount int64
	Currency     string
	// UsedCredits is how many of the credits of the purchase were used. Their part of the
	// price does not come back (Purchase.StartRequested).
	UsedCredits int64
	// TrialEnds is the end of the trial of a subscription, or zero without one.
	TrialEnds time.Time
	// Nothing is true when there is nothing left to end or to pay back.
	Nothing bool
	// Waits is true while a renewal with the added seats is not paid, or its credits are
	// not added. The customer gets their part of it back after that.
	Waits bool

	// parts is what the customer paid for the purchase, and refunds what is still to be
	// paid back of it.
	parts   []paidPart
	refunds []refund
	// open is whether the subscription still has what was bought, and remove how many of
	// the added seats.
	open   bool
	remove int
	// created is the time of the invoice of added seats, and newest that of the last
	// invoice of the subscription.
	created, newest int64
}

// paidPart is an amount for a purchase in one invoice, or in the payment of a credit
// pack, with the credits that it gave.
type paidPart struct {
	payments []payment
	amount   int64
	credits  PaymentCredits
}

type payment struct {
	intent string
	paid   int64
}

// partOf returns an amount of a paid invoice.
func partOf(inv *stripe.Invoice, amount, credits int64) paidPart {
	part := paidPart{amount: amount, credits: PaymentCredits{Payment: inv.ID, Credits: credits}}
	if inv.Payments == nil {
		return part
	}
	for _, pay := range inv.Payments.Data {
		if pay.Status == "paid" && pay.Payment != nil && pay.Payment.PaymentIntent != nil {
			part.payments = append(part.payments, payment{pay.Payment.PaymentIntent.ID, pay.AmountPaid})
		}
	}
	return part
}

// refund is the part of a payment that is still to be paid back.
type refund struct {
	paymentIntent string
	amount        int64
}

// purchaseKey is the metadata of a refund with the purchase that it is for.
const purchaseKey = "purchase"

// WithdrawalOf returns what a withdrawal from a purchase gives back. Nothing changes. A
// payment that was refunded before, by Bowrain or by Link, counts only with what is left
// of it.
func (c *StripeClient) WithdrawalOf(ctx context.Context, store PurchaseStore, p Purchase) (Withdrawal, error) {
	w, err := c.purchased(ctx, p)
	if err != nil {
		return w, err
	}
	uses, err := store.UnusedCredits(ctx, p, w.credits())
	if err != nil {
		return w, err
	}
	for _, part := range w.parts {
		if err := c.giveBack(ctx, &w, p, part, uses[part.credits.Payment]); err != nil {
			return w, err
		}
	}
	w.UsedCredits = usedOf(p, uses)
	w.Nothing = !w.open && len(w.refunds) == 0
	return w, nil
}

// credits returns the credits that the payments for a purchase gave.
func (w Withdrawal) credits() []PaymentCredits {
	out := make([]PaymentCredits, len(w.parts))
	for i, part := range w.parts {
		out[i] = part.credits
	}
	return out
}

// usedOf returns how many credits of a purchase the customer pays for.
func usedOf(p Purchase, uses map[string]CreditUse) int64 {
	if !p.StartRequested {
		return 0
	}
	used := map[string]int64{}
	for _, u := range uses {
		used[u.Allocation] = u.Granted - u.Unused
	}
	var sum int64
	for _, credits := range used {
		sum += credits
	}
	return sum
}

// purchased returns a withdrawal with what the customer bought and paid.
func (c *StripeClient) purchased(ctx context.Context, p Purchase) (Withdrawal, error) {
	switch p.Kind {
	case PurchaseTrial, PurchasePlan:
		return c.purchasedSubscription(ctx, p)
	case PurchaseSeats:
		return c.purchasedSeats(ctx, p)
	case PurchaseCredits:
		return c.purchasedCredits(ctx, p)
	}
	return Withdrawal{}, fmt.Errorf("unknown purchase %q", p.Kind)
}

// purchasedSubscription has every payment of the subscription.
func (c *StripeClient) purchasedSubscription(ctx context.Context, p Purchase) (w Withdrawal, err error) {
	sub, err := c.sc.V1Subscriptions.Retrieve(ctx, p.SubscriptionID, nil)
	if missingInStripe(err) {
		return w, ErrNoStripeSubscription
	}
	if err != nil {
		return w, fmt.Errorf("read stripe subscription: %w", err)
	}
	state := stripeSubscription(sub)
	w = Withdrawal{Seats: state.Seats, Currency: string(sub.Currency), open: !state.Finished()}
	if sub.TrialEnd > 0 {
		w.TrialEnds = time.Unix(sub.TrialEnd, 0).UTC()
	}
	invoices, err := c.invoicesSince(ctx, p.SubscriptionID, time.Time{})
	if err != nil {
		return w, err
	}
	for _, inv := range invoices {
		// Stripe stops to collect the ones that are not paid when the subscription ends.
		if inv.Status == stripe.InvoiceStatusPaid {
			w.parts = append(w.parts, partOf(inv, inv.AmountPaid, 0))
		}
	}
	return w, nil
}

// purchasedSeats has the payment for added seats, and their part of each renewal after it.
func (c *StripeClient) purchasedSeats(ctx context.Context, p Purchase) (w Withdrawal, err error) {
	params := &stripe.InvoiceRetrieveParams{}
	params.AddExpand("payments")
	inv, err := c.sc.V1Invoices.Retrieve(ctx, p.ID, params)
	if err != nil {
		return w, fmt.Errorf("read the invoice of added seats: %w", err)
	}
	sub, err := c.sc.V1Subscriptions.Retrieve(ctx, p.SubscriptionID, nil)
	if missingInStripe(err) {
		return w, ErrNoStripeSubscription
	}
	if err != nil {
		return w, fmt.Errorf("read stripe subscription: %w", err)
	}
	before, after := seatsOfChange(inv.Lines)
	w = Withdrawal{Seats: max(after-before, 0), Currency: string(inv.Currency), created: inv.Created, newest: inv.Created}
	w.remove = w.Seats
	w.parts = []paidPart{partOf(inv, inv.AmountPaid, 0)}
	_, removed := parseRemovedSeats(sub.Metadata[p.ID])
	ended := stripeSubscription(sub).Finished()
	later, err := c.invoicesSince(ctx, p.SubscriptionID, time.Unix(inv.Created, 0))
	if err != nil {
		return w, err
	}
	if len(later) > 0 {
		w.newest = later[0].Created
	}
	latest := true
	for _, r := range later {
		if r.BillingReason != stripe.InvoiceBillingReasonSubscriptionCycle {
			continue
		}
		// A renewal with fewer seats has only some of the added ones, or none.
		_, all := seatsOfChange(r.Lines)
		added := max(min(w.Seats, all-(before-removedBetween(sub.Metadata, inv.Created, r.Created))), 0)
		if latest {
			w.remove, latest = added, false
		}
		if added == 0 {
			continue
		}
		if r.Status != stripe.InvoiceStatusPaid {
			unpaid := r.Status == stripe.InvoiceStatusDraft || r.Status == stripe.InvoiceStatusOpen
			w.Waits = w.Waits || unpaid && !ended
			continue
		}
		part := (r.AmountPaid*int64(added) + int64(all) - 1) / int64(all)
		w.parts = append(w.parts, partOf(r, part, TeamCreditsPerEditor*int64(added)))
	}
	w.open = w.remove > 0 && !removed && !ended
	return w, nil
}

// removedBetween returns how many seats a renewal lacks because the customer withdrew
// from an earlier purchase of seats, after the purchase at the time bought. An earlier
// removal is in the number of seats before that purchase already, and a later one is not
// in the renewal.
func removedBetween(metadata map[string]string, bought, renewed int64) int {
	seats := 0
	for _, value := range metadata {
		if r, ok := parseRemovedSeats(value); ok && r.created < bought && r.after >= bought && r.after < renewed {
			seats += r.seats
		}
	}
	return seats
}

// purchasedCredits has the payment of a credit pack.
func (c *StripeClient) purchasedCredits(ctx context.Context, p Purchase) (Withdrawal, error) {
	sess, err := c.sc.V1CheckoutSessions.Retrieve(ctx, p.ID, nil)
	if err != nil {
		return Withdrawal{}, fmt.Errorf("read the payment of a credit pack: %w", err)
	}
	w := Withdrawal{Currency: string(sess.Currency)}
	if sess.PaymentIntent != nil {
		w.parts = []paidPart{{
			payments: []payment{{sess.PaymentIntent.ID, sess.AmountTotal}},
			amount:   sess.AmountTotal,
			credits:  PaymentCredits{Payment: p.ID},
		}}
	}
	return w, nil
}

// seatsOfChange returns the number of seats before and after an invoice. The invoice of
// a change takes back the seats from before in a line below zero. The one of a whole
// period has no such line.
func seatsOfChange(lines *stripe.InvoiceLineItemList) (before, after int) {
	if lines == nil {
		return 0, 0
	}
	for _, line := range lines.Data {
		if line.Amount < 0 {
			before = int(line.Quantity)
		} else {
			after = int(line.Quantity)
		}
	}
	return before, after
}

// invoicesSince returns the invoices of a subscription after a time with their payments,
// from the newest.
func (c *StripeClient) invoicesSince(ctx context.Context, subscriptionID string, after time.Time) ([]*stripe.Invoice, error) {
	params := &stripe.InvoiceListParams{Subscription: stripe.String(subscriptionID)}
	params.Limit = stripe.Int64(100)
	params.AddExpand("data.payments")
	var out []*stripe.Invoice
	for inv, err := range c.sc.V1Invoices.List(ctx, params).All(ctx) {
		if err != nil {
			return nil, fmt.Errorf("list the invoices of a subscription: %w", err)
		}
		if !time.Unix(inv.Created, 0).After(after) {
			break
		}
		out = append(out, inv)
	}
	return out, nil
}

// giveBack adds a part to a withdrawal, spread over its payments. The unused credits have
// their part of what is left of a payment after the refunds for other purchases, and after
// those by Link. A refund that this withdrawal made in an earlier attempt counts, and is
// not made again.
func (c *StripeClient) giveBack(ctx context.Context, w *Withdrawal, p Purchase, part paidPart, use CreditUse) error {
	rest := part.amount
	for _, pay := range part.payments {
		all, own, err := c.refundsOf(ctx, pay.intent, p.ID)
		if err != nil {
			return err
		}
		left := max(min(rest, pay.paid-(all-own)), 0)
		rest = max(rest-pay.paid, 0)
		w.Paid += left
		if own > 0 {
			w.Amount += own
			continue
		}
		if p.StartRequested {
			left = use.refundOf(left)
		}
		if left > 0 {
			w.Amount += left
			w.refunds = append(w.refunds, refund{paymentIntent: pay.intent, amount: left})
		}
	}
	return nil
}

// refundsOf returns what was paid back of a payment: all of it, and the part of one
// purchase. The money of a dispute is with the customer until Stripe wins it.
func (c *StripeClient) refundsOf(ctx context.Context, paymentIntent, purchase string) (all, own int64, err error) {
	params := &stripe.RefundListParams{PaymentIntent: stripe.String(paymentIntent)}
	params.Limit = stripe.Int64(100)
	for r, err := range c.sc.V1Refunds.List(ctx, params).All(ctx) {
		if err != nil {
			return 0, 0, fmt.Errorf("list the refunds of a payment: %w", err)
		}
		if r.Status == stripe.RefundStatusFailed || r.Status == stripe.RefundStatusCanceled {
			continue
		}
		all += r.Amount
		if r.Metadata[purchaseKey] == purchase {
			own += r.Amount
		}
	}
	disputes := &stripe.DisputeListParams{PaymentIntent: stripe.String(paymentIntent)}
	for d, err := range c.sc.V1Disputes.List(ctx, disputes).All(ctx) {
		if err != nil {
			return 0, 0, fmt.Errorf("list the disputes of a payment: %w", err)
		}
		switch d.Status {
		case stripe.DisputeStatusNeedsResponse, stripe.DisputeStatusUnderReview, stripe.DisputeStatusLost,
			stripe.DisputeStatusAppealNeedsResponse, stripe.DisputeStatusAppealUnderReview, stripe.DisputeStatusPrevented:
			all += d.Amount
		}
	}
	return all, own, nil
}

// Withdraw carries out the withdrawal from a purchase: it ends the subscription, or
// removes the added seats, takes back the unused credits, and pays the customer back. It
// can run again after an error, and then makes only what is missing.
//
// The credits come before the money. What is stored about them sets the amount, so it is
// the same after an error, and credits that were paid back cannot be used.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) Withdraw(ctx context.Context, store PurchaseStore, p Purchase) (Withdrawal, error) {
	w, err := c.purchased(ctx, p)
	if err != nil {
		return Withdrawal{}, err
	}
	switch p.Kind {
	case PurchaseTrial, PurchasePlan:
		err = c.endNow(ctx, p.SubscriptionID)
	case PurchaseSeats:
		err = c.removeSeats(ctx, p, w)
	}
	if err != nil {
		return Withdrawal{}, err
	}
	uses, err := store.TakeBackCredits(ctx, p, w.credits())
	if err != nil {
		return Withdrawal{}, err
	}
	for _, part := range w.parts {
		use, known := uses[part.credits.Payment]
		if !known && part.credits.Credits > 0 {
			w.Waits = true
			continue
		}
		if err := c.giveBack(ctx, &w, p, part, use); err != nil {
			return Withdrawal{}, err
		}
	}
	w.UsedCredits = usedOf(p, uses)
	for _, r := range w.refunds {
		params := &stripe.RefundCreateParams{
			PaymentIntent: stripe.String(r.paymentIntent),
			Amount:        new(r.amount),
			Reason:        stripe.String(string(stripe.RefundReasonRequestedByCustomer)),
			Metadata:      map[string]string{purchaseKey: p.ID, "workspace_id": p.WorkspaceID},
		}
		params.SetIdempotencyKey("withdraw/" + p.ID + "/" + r.paymentIntent)
		if _, err := c.sc.V1Refunds.Create(ctx, params); err != nil {
			return Withdrawal{}, fmt.Errorf("refund a payment: %w", err)
		}
	}
	return w, nil
}

// endNow ends a subscription at once. One that has ended stays as it is.
func (c *StripeClient) endNow(ctx context.Context, subscriptionID string) error {
	sub, err := c.subscriptionWithDetails(ctx, subscriptionID)
	if err != nil {
		return err
	}
	if stripeSubscription(sub).Finished() {
		return nil
	}
	if err := c.undoChange(ctx, sub); err != nil {
		return err
	}
	if _, err := c.sc.V1Subscriptions.Cancel(ctx, subscriptionID, nil); err != nil {
		return fmt.Errorf("end the subscription: %w", err)
	}
	return nil
}

// removedSeats is the value for a withdrawn purchase of seats in the metadata of its
// subscription: how many seats were removed, how many were planned for the end of the
// period, the time of the purchase, and that of the last invoice before the removal.
type removedSeats struct {
	seats, planned int
	created, after int64
}

func (r removedSeats) String() string {
	return fmt.Sprintf("removed=%d planned=%d created=%d after=%d", r.seats, r.planned, r.created, r.after)
}

func parseRemovedSeats(value string) (r removedSeats, ok bool) {
	_, err := fmt.Sscanf(value, "removed=%d planned=%d created=%d after=%d", &r.seats, &r.planned, &r.created, &r.after)
	return r, err == nil
}

// removeSeats takes added seats off a subscription at once, without a proration, because
// their payment is refunded. A smaller number of seats that is planned for the end of the
// period stays planned.
//
// The same request stores the purchase in the metadata of the subscription
// (removedSeats). So a second attempt removes no seats again.
func (c *StripeClient) removeSeats(ctx context.Context, p Purchase, w Withdrawal) error {
	sub, err := c.subscriptionWithDetails(ctx, p.SubscriptionID)
	if err != nil {
		return err
	}
	state := stripeSubscription(sub)
	if w.remove == 0 || state.Finished() {
		return nil
	}
	planned := state.PlannedSeats
	if stored, ok := parseRemovedSeats(sub.Metadata[p.ID]); ok {
		if planned > 0 {
			return nil
		}
		planned = stored.planned
	} else {
		if err := c.undoChange(ctx, sub); err != nil {
			return err
		}
		sub, err = c.sc.V1Subscriptions.Update(ctx, state.ID, &stripe.SubscriptionUpdateParams{
			Items: []*stripe.SubscriptionUpdateItemParams{{
				ID:       stripe.String(state.ItemID),
				Quantity: new(int64(max(state.Seats-w.remove, MinSeats))),
			}},
			ProrationBehavior: stripe.String("none"),
			Metadata:          map[string]string{p.ID: removedSeats{w.remove, planned, w.created, w.newest}.String()},
		})
		if err != nil {
			return fmt.Errorf("remove the seats: %w", err)
		}
		state = stripeSubscription(sub)
	}
	if planned == 0 || planned >= state.Seats {
		return nil
	}
	return c.scheduleChange(ctx, changing{sub: sub, state: state, priceID: state.PriceID, seats: planned})
}
