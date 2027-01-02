package billing

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// Withdrawal is what a customer gets back for a purchase.
type Withdrawal struct {
	// Paid is what the customer paid for the purchase and has not got back, with its VAT,
	// in the smallest unit of Currency. Amount is the part of it that they get back.
	Paid, Amount int64
	Currency     string
	// Country is the country of the billing address of the purchase, such as NO, or "" when
	// it is not known.
	Country string
	// UsedCredits is how many of the credits of the purchase were used. Their part of the
	// price does not come back (Purchase.StartRequested).
	UsedCredits int64
	// TrialEnds is the end of the trial of a subscription, or zero without one.
	TrialEnds time.Time
	// Nothing is true when there is nothing left to end or to pay back.
	Nothing bool

	// credits has the references of the credits that the payments for the purchase gave.
	credits []string
	// parts is what the customer paid for the purchase, and refunds what is still to be
	// paid back of it.
	parts   []paidPart
	refunds []refund
	// open is whether the subscription has not ended.
	open bool
}

// paidPart is the part of a payment that paid for the credits of one invoice, or of a
// credit pack. The use of those credits sets how much of it the customer gets back.
type paidPart struct {
	// credits is the reference of the credits: the invoice, or the Checkout session.
	credits string
	intent  string
	// paid is the whole payment, and amount the part.
	paid, amount int64
}

// planParts returns what the customer paid for a plan with the invoices of its
// subscription, from the newest: the ones since a time, or all without one. credits has
// the references of their credits.
//
// The invoice of a higher plan takes over the money for the rest of the period before it
// (creditOn). That money is in the payment of an earlier invoice, and it paid for the
// credits of the higher plan.
func planParts(invoices []*stripe.Invoice, since time.Time) (parts []paidPart, credits []string) {
	type moved struct {
		credits string
		amount  int64
	}
	var later []moved // the money in earlier payments that newer invoices took over
	for _, inv := range invoices {
		// Stripe stops to collect the ones that are not paid when the subscription ends.
		if inv.Status != stripe.InvoiceStatusPaid {
			continue
		}
		own := !paidAt(inv).Before(since)
		if !own && len(later) == 0 {
			break
		}
		money, credit := &purse{payments: paymentsOf(inv)}, creditOn(inv)
		var earlier []moved
		take := func(reference string, amount int64) {
			rest := amount - money.pay(reference, amount, &parts)
			if over := min(rest, credit); over > 0 {
				earlier = append(earlier, moved{reference, over})
				credit -= over
			}
		}
		for _, m := range later {
			take(m.credits, m.amount)
		}
		if own {
			credits = append(credits, inv.ID)
			take(inv.ID, math.MaxInt64)
		}
		later = earlier
	}
	return parts, credits
}

// paidAt is when an invoice was paid.
func paidAt(inv *stripe.Invoice) time.Time {
	if inv.StatusTransitions == nil || inv.StatusTransitions.PaidAt == 0 {
		return time.Unix(inv.Created, 0).UTC()
	}
	return time.Unix(inv.StatusTransitions.PaidAt, 0).UTC()
}

type payment struct {
	intent     string
	paid, left int64
}

// paymentsOf returns the payments of an invoice.
func paymentsOf(inv *stripe.Invoice) []payment {
	if inv.Payments == nil {
		return nil
	}
	var out []payment
	for _, pay := range inv.Payments.Data {
		if pay.Status == "paid" && pay.Payment != nil && pay.Payment.PaymentIntent != nil {
			out = append(out, payment{intent: pay.Payment.PaymentIntent.ID, paid: pay.AmountPaid, left: pay.AmountPaid})
		}
	}
	return out
}

// purse is the money of the payments of an invoice, as far as no part has it.
type purse struct{ payments []payment }

// pay adds up to an amount of the money to parts, for the credits with a reference. It
// returns how much there was.
func (m *purse) pay(credits string, amount int64, parts *[]paidPart) int64 {
	var sum int64
	for i := range m.payments {
		p := &m.payments[i]
		if n := min(p.left, amount-sum); n > 0 {
			*parts = append(*parts, paidPart{credits: credits, intent: p.intent, paid: p.paid, amount: n})
			p.left -= n
			sum += n
		}
	}
	return sum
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
	uses, err := store.UnusedCredits(ctx, p, w.credits)
	if err != nil {
		return w, err
	}
	if err := c.giveBack(ctx, &w, p, uses); err != nil {
		return w, err
	}
	w.UsedCredits = usedOf(p, uses)
	w.Nothing = !w.open && len(w.refunds) == 0
	return w, nil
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
	case PurchaseCredits:
		return c.purchasedCredits(ctx, p)
	}
	return Withdrawal{}, fmt.Errorf("unknown purchase %q", p.Kind)
}

// purchasedSubscription has the payments for the plan (Purchase.PaidSince). In a trial,
// somebody can have ended it with a payment that is not recorded yet, so each payment
// counts.
func (c *StripeClient) purchasedSubscription(ctx context.Context, p Purchase) (w Withdrawal, err error) {
	sub, err := c.sc.V1Subscriptions.Retrieve(ctx, p.SubscriptionID, nil)
	if missingInStripe(err) {
		return w, ErrNoStripeSubscription
	}
	if err != nil {
		return w, fmt.Errorf("read stripe subscription: %w", err)
	}
	w = Withdrawal{Currency: string(sub.Currency), open: !stripeSubscription(sub).Finished()}
	if sub.TrialEnd > 0 {
		w.TrialEnds = time.Unix(sub.TrialEnd, 0).UTC()
	}
	invoices, err := c.invoicesOf(ctx, p.SubscriptionID)
	if err != nil {
		return w, err
	}
	for _, inv := range invoices {
		if w.Country == "" {
			w.Country = countryOf(inv.CustomerAddress)
		}
	}
	var since time.Time
	if p.Kind == PurchasePlan {
		since = p.PaidSince.Truncate(time.Second)
	}
	w.parts, w.credits = planParts(invoices, since)
	return w, nil
}

// purchasedCredits has the payment of a credit pack.
func (c *StripeClient) purchasedCredits(ctx context.Context, p Purchase) (Withdrawal, error) {
	sess, err := c.sc.V1CheckoutSessions.Retrieve(ctx, p.ID, nil)
	if err != nil {
		return Withdrawal{}, fmt.Errorf("read the payment of a credit pack: %w", err)
	}
	w := Withdrawal{Currency: string(sess.Currency)}
	if sess.CustomerDetails != nil {
		w.Country = countryOf(sess.CustomerDetails.Address)
	}
	if sess.PaymentIntent != nil {
		w.credits = []string{p.ID}
		w.parts = []paidPart{{credits: p.ID, intent: sess.PaymentIntent.ID, paid: sess.AmountTotal, amount: sess.AmountTotal}}
	}
	return w, nil
}

// invoicesOf returns the invoices of a subscription with their payments, from the newest.
func (c *StripeClient) invoicesOf(ctx context.Context, subscriptionID string) ([]*stripe.Invoice, error) {
	params := &stripe.InvoiceListParams{Subscription: stripe.String(subscriptionID)}
	params.Limit = stripe.Int64(100)
	params.AddExpand("data.payments")
	var out []*stripe.Invoice
	for inv, err := range c.sc.V1Invoices.List(ctx, params).All(ctx) {
		if err != nil {
			return nil, fmt.Errorf("list the invoices of a subscription: %w", err)
		}
		out = append(out, inv)
	}
	return out, nil
}

// giveBack sets what the customer gets back of each payment. The unused credits have their
// part of what is left of it after the refunds for other purchases, and after those by
// Link. A refund that this withdrawal made in an earlier attempt counts, and is not made
// again.
func (c *StripeClient) giveBack(ctx context.Context, w *Withdrawal, p Purchase, uses map[string]CreditUse) error {
	done := map[string]bool{}
	for _, first := range w.parts {
		if done[first.intent] {
			continue
		}
		done[first.intent] = true
		all, own, err := c.refundsOf(ctx, first.intent, p.ID)
		if err != nil {
			return err
		}
		left, back := max(first.paid-(all-own), 0), int64(0)
		for _, part := range w.parts {
			if part.intent != first.intent {
				continue
			}
			amount := min(part.amount, left)
			left -= amount
			w.Paid += amount
			if p.StartRequested {
				amount = uses[part.credits].refundOf(amount)
			}
			back += amount
		}
		switch {
		case own > 0:
			w.Amount += own
		case back > 0:
			w.Amount += back
			w.refunds = append(w.refunds, refund{paymentIntent: first.intent, amount: back})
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

// Withdraw carries out the withdrawal from a purchase: it ends the subscription, takes
// back the unused credits, and pays the customer back. It can run again after an error,
// and then makes only what is missing.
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
	if p.SubscriptionID != "" {
		if err := c.endNow(ctx, p.SubscriptionID); err != nil {
			return Withdrawal{}, err
		}
	}
	uses, err := store.TakeBackCredits(ctx, p, w.credits)
	if err != nil {
		return Withdrawal{}, err
	}
	if err := c.giveBack(ctx, &w, p, uses); err != nil {
		return Withdrawal{}, err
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
	state := stripeSubscription(sub)
	if state.Finished() {
		return nil
	}
	if err := c.releaseSchedule(ctx, state); err != nil {
		return err
	}
	if _, err := c.sc.V1Subscriptions.Cancel(ctx, subscriptionID, nil); err != nil {
		return fmt.Errorf("end the subscription: %w", err)
	}
	return nil
}
