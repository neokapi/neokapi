package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// Account is what the owner of a workspace reads about the paid plan. An amount
// is in the smallest unit of its currency, such as cents.
type Account struct {
	// Subscription is nil for a workspace that pays for no plan.
	Subscription *AccountSubscription `json:"subscription"`
	// Card pays the next invoice. It is nil when Stripe has none.
	Card *PaymentCard `json:"card"`
}

// AccountSubscription is the paid plan of a workspace, as Stripe has it now.
type AccountSubscription struct {
	Plan   Plan   `json:"plan"`
	Status string `json:"status"`
	// Amount is the price per month, without VAT.
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	// PeriodEnd is the end of the paid period, when the next payment is due.
	PeriodEnd time.Time `json:"period_end,omitzero"`
	// NextPayment is nil when no payment follows, or when Stripe could not
	// calculate it.
	NextPayment *NextPayment `json:"next_payment"`
	// CancelAt is the date the plan ends, after a cancellation.
	CancelAt *time.Time `json:"cancel_at"`
	// OpenInvoice is an invoice whose payment failed or waits for a confirmation.
	OpenInvoice *OpenInvoice `json:"open_invoice"`
	// Scheduled is another plan from the end of the paid period.
	Scheduled *ScheduledPlan `json:"scheduled"`
	// Waiting is a higher plan whose payment is not complete. Its payment is in neither
	// NextPayment nor OpenInvoice.
	Waiting *WaitingPlan `json:"waiting"`
}

// ScheduledPlan is a change of the plan with a date.
type ScheduledPlan struct {
	Plan Plan      `json:"plan"`
	At   time.Time `json:"at"`
	// Amount is the price per month, without VAT.
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// WaitingPlan is a change of the plan that starts with its payment.
type WaitingPlan struct {
	Plan Plan `json:"plan"`
	// Due is what is to pay, with its VAT.
	Due int64 `json:"due"`
	// Confirm is true when the bank wants a confirmation of the payment.
	Confirm   bool      `json:"confirm"`
	ExpiresAt time.Time `json:"expires_at"`
}

// NextPayment is the payment at the end of the paid period.
type NextPayment struct {
	At time.Time `json:"at"`
	// Amount is the total with its VAT.
	Amount int64 `json:"amount"`
}

// OpenInvoice is an invoice that is not paid.
type OpenInvoice struct {
	Amount int64 `json:"amount"`
	// Confirm is true when the bank wants a confirmation of the payment. Only the buyer
	// can give it, so Stripe does not try the payment again.
	Confirm bool `json:"confirm"`
}

// PaymentCard is the payment method for the next invoice. Brand is the name of
// the card's network, or the type of a payment method that is not a card.
type PaymentCard struct {
	Brand    string `json:"brand"`
	Last4    string `json:"last4,omitempty"`
	ExpMonth int64  `json:"exp_month,omitempty"`
	ExpYear  int64  `json:"exp_year,omitempty"`
}

// AccountOf returns the paid plan and the card of a customer. currentID is the
// subscription Bowrain has for the workspace, or "". The second result is the
// subscription behind the answer, for a caller that updates its own record; its
// ID is "" without one.
func (c *StripeClient) AccountOf(ctx context.Context, customerID, currentID string) (Account, StripeSubscription, error) {
	sub, err := c.currentWithDetails(ctx, customerID, currentID)
	if errors.Is(err, ErrNoStripeSubscription) {
		account, err := c.customerAccount(ctx, customerID)
		return account, StripeSubscription{}, err
	}
	if err != nil {
		return Account{}, StripeSubscription{}, err
	}
	state := stripeSubscription(sub)
	account := Account{
		Card: cardOf(chargedCard(sub)),
		Subscription: &AccountSubscription{
			Plan:      state.Plan,
			Status:    string(state.Status),
			PeriodEnd: state.PeriodEnd,
			CancelAt:  state.CancelAt,
		},
	}
	out := account.Subscription
	if len(sub.Items.Data) > 0 && sub.Items.Data[0].Price != nil {
		price := priceOf(sub.Items.Data[0].Price)
		out.Amount, out.Currency = price.Amount, price.Currency
	}
	if state.PlannedPlan != "" {
		price, err := c.PlanPrice(ctx, state.PlannedPlan)
		if err != nil {
			return Account{}, StripeSubscription{}, err
		}
		out.Scheduled = &ScheduledPlan{Plan: state.PlannedPlan, At: state.PeriodEnd, Amount: price.Amount, Currency: price.Currency}
	}
	if inv := sub.LatestInvoice; inv != nil && inv.Status == stripe.InvoiceStatusOpen {
		confirm, err := c.NeedsConfirmation(ctx, inv.ID)
		if err != nil {
			return Account{}, StripeSubscription{}, err
		}
		if out.Waiting = waitingPlan(sub, state.Plan); out.Waiting != nil {
			out.Waiting.Due, out.Waiting.Confirm = inv.AmountRemaining, confirm
		} else {
			out.OpenInvoice = &OpenInvoice{Amount: inv.AmountRemaining, Confirm: confirm}
		}
	}
	if state.CancelAt == nil && out.OpenInvoice == nil && state.GivesPlan() {
		out.NextPayment = c.nextPayment(ctx, state)
	}
	return account, state, nil
}

// currentWithDetails reads the workspace's subscription with its card, schedule
// and last invoice: the one with currentID, or the customer's open one when that
// has ended. It returns ErrNoStripeSubscription when there is none.
func (c *StripeClient) currentWithDetails(ctx context.Context, customerID, currentID string) (*stripe.Subscription, error) {
	if currentID != "" {
		sub, err := c.subscriptionWithDetails(ctx, currentID)
		if err == nil && stripeSubscription(sub).Open() {
			return sub, nil
		}
		if err != nil && !errors.Is(err, ErrNoStripeSubscription) {
			return nil, err
		}
	}
	subs, err := c.UnfinishedSubscriptions(ctx, customerID)
	if errors.Is(err, ErrNoStripeCustomer) {
		return nil, ErrNoStripeSubscription
	}
	if err != nil {
		return nil, err
	}
	current, ok := currentOf(subs, currentID)
	if !ok {
		return nil, ErrNoStripeSubscription
	}
	return c.subscriptionWithDetails(ctx, current.ID)
}

func (c *StripeClient) subscriptionWithDetails(ctx context.Context, id string) (*stripe.Subscription, error) {
	params := &stripe.SubscriptionRetrieveParams{}
	params.AddExpand("default_payment_method")
	params.AddExpand("customer.invoice_settings.default_payment_method")
	params.AddExpand("latest_invoice")
	params.AddExpand("schedule")
	sub, err := c.sc.V1Subscriptions.Retrieve(ctx, id, params)
	if missingInStripe(err) {
		return nil, ErrNoStripeSubscription
	}
	if err != nil {
		return nil, fmt.Errorf("read stripe subscription: %w", err)
	}
	return sub, nil
}

// customerAccount returns the account of a customer without a paid plan.
func (c *StripeClient) customerAccount(ctx context.Context, customerID string) (Account, error) {
	params := &stripe.CustomerRetrieveParams{}
	params.AddExpand("invoice_settings.default_payment_method")
	cust, err := c.sc.V1Customers.Retrieve(ctx, customerID, params)
	if missingInStripe(err) {
		return Account{}, nil
	}
	if err != nil {
		return Account{}, fmt.Errorf("read stripe customer: %w", err)
	}
	var account Account
	if !cust.Deleted && cust.InvoiceSettings != nil {
		account.Card = cardOf(cust.InvoiceSettings.DefaultPaymentMethod)
	}
	return account, nil
}

// chargedCard returns the payment method that pays the invoices of a subscription.
// After a change of the card the subscription still has the id of the one from
// before, which is detached from the customer, and the default of the customer
// pays.
func chargedCard(sub *stripe.Subscription) *stripe.PaymentMethod {
	own := sub.DefaultPaymentMethod
	if own != nil && own.Customer != nil {
		return own
	}
	if sub.Customer != nil && sub.Customer.InvoiceSettings != nil && sub.Customer.InvoiceSettings.DefaultPaymentMethod != nil {
		return sub.Customer.InvoiceSettings.DefaultPaymentMethod
	}
	return own
}

func cardOf(pm *stripe.PaymentMethod) *PaymentCard {
	switch {
	case pm == nil || pm.Type == "":
		return nil
	case pm.Card != nil:
		return &PaymentCard{Brand: string(pm.Card.Brand), Last4: pm.Card.Last4, ExpMonth: pm.Card.ExpMonth, ExpYear: pm.Card.ExpYear}
	default:
		return &PaymentCard{Brand: string(pm.Type)}
	}
}

// waitingPlan returns the change of a subscription that waits for its payment, or nil.
func waitingPlan(sub *stripe.Subscription, now Plan) *WaitingPlan {
	update := sub.PendingUpdate
	if update == nil || len(update.SubscriptionItems) == 0 {
		return nil
	}
	waiting := &WaitingPlan{Plan: now, ExpiresAt: time.Unix(update.ExpiresAt, 0).UTC()}
	if price := update.SubscriptionItems[0].Price; price != nil {
		if plan := priceOf(price).Plan; plan != "" {
			waiting.Plan = plan
		}
	}
	return waiting
}

// nextPayment returns the payment at the end of the paid period. The page is
// complete without it, so a failure is logged.
func (c *StripeClient) nextPayment(ctx context.Context, sub StripeSubscription) *NextPayment {
	params := &stripe.InvoiceCreatePreviewParams{}
	if sub.ScheduleID != "" {
		params.Schedule = stripe.String(sub.ScheduleID)
	} else {
		params.Subscription = stripe.String(sub.ID)
	}
	inv, err := c.sc.V1Invoices.CreatePreview(ctx, params)
	if err != nil {
		slog.WarnContext(ctx, "cannot preview the next invoice", "subscription", sub.ID, "error", err)
		return nil
	}
	return &NextPayment{At: sub.PeriodEnd, Amount: inv.AmountDue}
}
