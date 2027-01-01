package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// FirstPaymentRequest is the plan that the owner wants for a workspace that pays for
// none.
type FirstPaymentRequest struct {
	Plan    Plan
	PriceID string
	// TrialDays is the length of the trial that the first payment follows, or 0.
	TrialDays int
}

// FirstPayment is what a plan costs a workspace that pays for none. An amount is in the
// smallest unit of Currency and without VAT, which the payment form adds for the address
// that the owner enters there.
type FirstPayment struct {
	Plan     Plan      `json:"plan"`
	StartsAt time.Time `json:"starts_at"`
	// DueNow is the amount to pay for the plan to start.
	DueNow int64 `json:"due_now"`
	// Amount is the price per month.
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	// CreditsNow is the AI credits that the workspace gets when the plan starts, and
	// MonthlyCredits those of each month after it.
	CreditsNow     int64 `json:"credits_now"`
	MonthlyCredits int64 `json:"monthly_credits"`
	// TrialEndsAt is the end of the trial, when the first payment is due. It is nil
	// without a trial.
	TrialEndsAt *time.Time `json:"trial_ends_at,omitempty"`
}

// PaymentOutcome is the state of a payment after a request.
type PaymentOutcome struct {
	Status PaymentStatus `json:"status"`
	// ClientSecret opens the confirmation of the card's bank.
	ClientSecret string `json:"client_secret,omitempty"`
}

// PaymentStatus is what is left to do for a payment.
type PaymentStatus string

const (
	// PaymentDone is a payment that is complete, or a change without a payment.
	PaymentDone PaymentStatus = "done"
	// PaymentConfirm is a payment that the card's bank asks the owner to confirm.
	PaymentConfirm PaymentStatus = "confirm"
	// PaymentProcessing is a payment whose result comes later.
	PaymentProcessing PaymentStatus = "processing"
)

// CardError is a payment that the card's bank or Stripe declined. Its message
// is for the owner.
type CardError struct {
	Message string
}

func (e *CardError) Error() string { return "the payment was declined: " + e.Message }

// PreviewFirstPayment returns what a plan costs: the first month is due at once, or
// after the trial when it starts with one.
func (c *StripeClient) PreviewFirstPayment(ctx context.Context, req FirstPaymentRequest) (FirstPayment, error) {
	price, err := c.Price(ctx, req.PriceID)
	if err != nil {
		return FirstPayment{}, err
	}
	credits := CreditsForPlan(req.Plan)
	now := time.Now().UTC().Truncate(time.Second)
	p := FirstPayment{
		Plan: req.Plan, StartsAt: now, DueNow: price.Amount, Amount: price.Amount, Currency: price.Currency,
		CreditsNow: credits, MonthlyCredits: credits,
	}
	if req.TrialDays > 0 {
		p.DueNow, p.CreditsNow, p.TrialEndsAt = 0, FreeTrialGrantCredits, new(now.AddDate(0, 0, req.TrialDays))
	}
	return p, nil
}

// CancelPlan ends the subscription at the end of the paid period. One that gives
// no plan, because its invoices are not paid, ends at once.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) CancelPlan(ctx context.Context, subscriptionID string) error {
	sub, err := c.subscriptionWithDetails(ctx, subscriptionID)
	if err != nil {
		return err
	}
	state := stripeSubscription(sub)
	if state.Finished() || state.CancelAt != nil {
		return nil
	}
	// Somebody can plan another price in Stripe's Dashboard. Stripe rejects a
	// cancellation while such a schedule has the subscription.
	if err := c.releaseSchedule(ctx, state); err != nil {
		return err
	}
	if !state.GivesPlan() {
		_, err = c.sc.V1Subscriptions.Cancel(ctx, subscriptionID, nil)
	} else {
		_, err = c.sc.V1Subscriptions.Update(ctx, subscriptionID, &stripe.SubscriptionUpdateParams{CancelAtPeriodEnd: new(true)})
	}
	if err != nil {
		return fmt.Errorf("cancel the subscription: %w", err)
	}
	return nil
}

// KeepPlan undoes a cancellation.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) KeepPlan(ctx context.Context, subscriptionID string) error {
	sub, err := c.subscriptionWithDetails(ctx, subscriptionID)
	if err != nil {
		return err
	}
	params := &stripe.SubscriptionUpdateParams{}
	switch {
	case sub.CancelAtPeriodEnd:
		params.CancelAtPeriodEnd = new(false)
	case sub.CancelAt > 0:
		params.UnsetFields = append(params.UnsetFields, stripe.SubscriptionUpdateParamsUnsetFieldCancelAt)
	default:
		return nil
	}
	if _, err := c.sc.V1Subscriptions.Update(ctx, subscriptionID, params); err != nil {
		return fmt.Errorf("keep the subscription: %w", err)
	}
	return nil
}

// PayOpenInvoice pays an invoice whose payment failed with the card the workspace has
// now.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) PayOpenInvoice(ctx context.Context, subscriptionID string) (PaymentOutcome, error) {
	sub, err := c.subscriptionWithDetails(ctx, subscriptionID)
	if err != nil {
		return PaymentOutcome{}, err
	}
	return c.payLatest(ctx, sub)
}

func (c *StripeClient) payLatest(ctx context.Context, sub *stripe.Subscription) (PaymentOutcome, error) {
	if sub.LatestInvoice == nil || sub.LatestInvoice.Status != stripe.InvoiceStatusOpen {
		return PaymentOutcome{Status: PaymentDone}, nil
	}
	inv, err := c.sc.V1Invoices.Pay(ctx, sub.LatestInvoice.ID, nil)
	if serr, ok := errors.AsType[*stripe.Error](err); ok && serr.Code == stripe.ErrorCodeInvoicePaymentIntentRequiresAction {
		return c.invoiceOutcome(ctx, sub.LatestInvoice.ID)
	}
	if err != nil {
		return PaymentOutcome{}, paymentError(err, "pay the invoice")
	}
	if inv.Status != stripe.InvoiceStatusPaid {
		return PaymentOutcome{Status: PaymentProcessing}, nil
	}
	return PaymentOutcome{Status: PaymentDone}, nil
}

// invoiceWithPayment reads an invoice with its payment intent.
func (c *StripeClient) invoiceWithPayment(ctx context.Context, id string) (*stripe.Invoice, error) {
	params := &stripe.InvoiceRetrieveParams{}
	params.AddExpand("payments.data.payment.payment_intent")
	inv, err := c.sc.V1Invoices.Retrieve(ctx, id, params)
	if err != nil {
		return nil, fmt.Errorf("read the payment of an invoice: %w", err)
	}
	return inv, nil
}

// NeedsConfirmation reports whether the payment of an open invoice waits until the buyer
// confirms it at the bank.
func (c *StripeClient) NeedsConfirmation(ctx context.Context, invoiceID string) (bool, error) {
	inv, err := c.invoiceWithPayment(ctx, invoiceID)
	if err != nil {
		return false, err
	}
	intent := intentOf(inv)
	return inv.Status == stripe.InvoiceStatusOpen && intent != nil && needsConfirmation(intent), nil
}

func needsConfirmation(intent *stripe.PaymentIntent) bool {
	return intent.Status == stripe.PaymentIntentStatusRequiresAction || intent.Status == stripe.PaymentIntentStatusRequiresConfirmation
}

// invoiceOutcome returns what is left to do for the payment of an invoice.
func (c *StripeClient) invoiceOutcome(ctx context.Context, invoiceID string) (PaymentOutcome, error) {
	inv, err := c.invoiceWithPayment(ctx, invoiceID)
	if err != nil {
		return PaymentOutcome{}, err
	}
	if inv.Status == stripe.InvoiceStatusPaid {
		return PaymentOutcome{Status: PaymentDone}, nil
	}
	intent := intentOf(inv)
	if intent == nil {
		return PaymentOutcome{Status: PaymentProcessing}, nil
	}
	if needsConfirmation(intent) {
		return PaymentOutcome{Status: PaymentConfirm, ClientSecret: intent.ClientSecret}, nil
	}
	switch intent.Status {
	case stripe.PaymentIntentStatusRequiresPaymentMethod, stripe.PaymentIntentStatusCanceled:
		message := "Your card was declined."
		if intent.LastPaymentError != nil && intent.LastPaymentError.Msg != "" {
			message = intent.LastPaymentError.Msg
		}
		return PaymentOutcome{}, &CardError{Message: message}
	default:
		return PaymentOutcome{Status: PaymentProcessing}, nil
	}
}

// intentOf returns the payment intent of an invoice's default payment, or nil.
func intentOf(inv *stripe.Invoice) *stripe.PaymentIntent {
	if inv.Payments == nil {
		return nil
	}
	var intent *stripe.PaymentIntent
	for _, p := range inv.Payments.Data {
		if p.Payment != nil && p.Payment.PaymentIntent != nil && (intent == nil || p.IsDefault) {
			intent = p.Payment.PaymentIntent
		}
	}
	return intent
}

// paymentError returns a *CardError for a declined card, and another error with
// what failed.
func paymentError(err error, what string) error {
	if serr, ok := errors.AsType[*stripe.Error](err); ok && serr.Type == stripe.ErrorTypeCard {
		return &CardError{Message: serr.Msg}
	}
	return fmt.Errorf("%s: %w", what, err)
}

// releaseSchedule removes the schedule that somebody made for a subscription in Stripe.
// The subscription stays as it is.
func (c *StripeClient) releaseSchedule(ctx context.Context, sub StripeSubscription) error {
	if sub.ScheduleID == "" {
		return nil
	}
	if _, err := c.sc.V1SubscriptionSchedules.Release(ctx, sub.ScheduleID, nil); err != nil {
		return fmt.Errorf("release the schedule of the subscription %s: %w", sub.ID, err)
	}
	return nil
}
