package billing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// ChangeRequest is the plan and the seats the owner wants for the workspace's
// subscription.
type ChangeRequest struct {
	SubscriptionID string
	Plan           Plan
	// PriceID is the price of Plan. A change of the seats keeps the price the
	// workspace pays now.
	PriceID string
	Seats   int
	// TrialDays is the length of the trial that a first payment starts with, or 0.
	TrialDays int
	// ProrationDate and DueNow are from the preview the owner confirmed.
	ProrationDate time.Time
	DueNow        int64
}

// ChangePreview is what a change costs and when it starts.
type ChangePreview struct {
	Plan  Plan `json:"plan"`
	Seats int  `json:"seats"`
	// AtOnce is true for a change that starts when it is confirmed and paid.
	// Another one starts at StartsAt, the end of the paid period.
	AtOnce   bool      `json:"at_once"`
	StartsAt time.Time `json:"starts_at"`
	// DueNow is the amount to pay for the change to start, with its VAT.
	DueNow int64 `json:"due_now"`
	// CreditUsed is the part of the change that a credit from before pays.
	CreditUsed int64 `json:"credit_used"`
	// Credit is an amount already paid that lowers the next payments, with its
	// VAT.
	Credit int64 `json:"credit"`
	// CreditsNow is the AI credits that the workspace gets when the change starts,
	// and MonthlyCredits those of each month after it.
	CreditsNow     int64 `json:"credits_now"`
	MonthlyCredits int64 `json:"monthly_credits"`
	// TrialEndsAt is the end of the trial, when the first payment is due. It is nil
	// for a workspace without a trial.
	TrialEndsAt *time.Time `json:"trial_ends_at,omitempty"`
	// Amount is the price per month after the change, for all seats and without
	// VAT.
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	// ProrationDate is the time the amounts are for, in Unix seconds. The change
	// uses the same time, so it costs the same.
	ProrationDate int64 `json:"proration_date"`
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

// ErrPreviewOutdated is returned for a change whose amount is not the one the
// owner confirmed.
var ErrPreviewOutdated = errors.New("the amount of the change is not the confirmed one")

// previewValidFor is how long the owner may take to confirm an amount. The
// change is charged from the time of the preview, so an older or a later time
// would give another price.
const previewValidFor = 30 * time.Minute

// Reasons a subscription cannot change now.
var (
	errChangeOpenInvoice = refusal.New("an invoice is not paid. Pay it before you change the plan")
	errChangeCancelled   = refusal.New("the plan is cancelled. Keep it before you change it")
	errChangeScheduled   = refusal.New("another change is planned. Undo it before you make a new one")
	errChangeWaiting     = refusal.New("another change waits for its payment. Pay or undo it before you make a new one")
	errChangeByContact   = refusal.New("this plan is changed by contacting us")
	errChangeNoCard      = refusal.New("the workspace has no card. Add one before you change the plan")
)

// startsAtOnce reports whether a change of the subscription starts when it is
// confirmed. More of what a plan includes starts at once and is paid at once. A
// smaller plan and fewer seats start at the end of the paid period, because the
// owner has paid for the current ones until then. In a trial nothing is paid yet, so
// every change starts at once.
//
// The plans are compared by what they include, not by their price.
func (s StripeSubscription) startsAtOnce(plan Plan, seats int) bool {
	if s.TrialEnd != nil {
		return true
	}
	if plan != s.Plan {
		return slices.Index(Plans, plan) > slices.Index(Plans, s.Plan)
	}
	return seats > s.Seats
}

// changing is a subscription with a change for it.
type changing struct {
	sub     *stripe.Subscription
	state   StripeSubscription
	priceID string
	seats   int
	atOnce  bool
}

// change reads the subscription and returns the change, or the reason it cannot
// change now.
func (c *StripeClient) change(ctx context.Context, req ChangeRequest) (changing, error) {
	sub, err := c.subscriptionWithDetails(ctx, req.SubscriptionID)
	if err != nil {
		return changing{}, err
	}
	ch := changing{sub: sub, state: stripeSubscription(sub), priceID: req.PriceID, seats: req.Seats}
	if req.Plan == ch.state.Plan {
		ch.priceID = ch.state.PriceID
	}
	ch.atOnce = ch.state.startsAtOnce(req.Plan, req.Seats)
	status := ch.state.Status
	switch {
	case !slices.Contains(SelfServePlans, ch.state.Plan):
		return ch, errChangeByContact
	case sub.PendingUpdate != nil:
		return ch, errChangeWaiting
	case status != stripe.SubscriptionStatusActive && status != stripe.SubscriptionStatusTrialing:
		return ch, errChangeOpenInvoice
	case ch.state.CancelAt != nil:
		return ch, errChangeCancelled
	case nextPhase(sub.Schedule) != nil:
		return ch, errChangeScheduled
	}
	return ch, nil
}

// changesNothing reports whether the subscription has the wanted plan and seats.
func (ch changing) changesNothing() bool {
	return ch.priceID == ch.state.PriceID && ch.seats == ch.state.Seats
}

// PreviewChange returns the effect of a change. Nothing changes in Stripe.
func (c *StripeClient) PreviewChange(ctx context.Context, req ChangeRequest) (ChangePreview, error) {
	ch, err := c.change(ctx, req)
	if err != nil {
		return ChangePreview{}, err
	}
	price, err := c.Price(ctx, ch.priceID)
	if err != nil {
		return ChangePreview{}, err
	}
	p := ChangePreview{
		Plan: req.Plan, Seats: ch.seats, AtOnce: ch.atOnce, StartsAt: ch.state.PeriodEnd,
		Amount: price.Amount * int64(ch.seats), Currency: price.Currency,
		MonthlyCredits: MonthlyAllowance(req.Plan, ch.seats), TrialEndsAt: ch.state.TrialEnd,
	}
	if !ch.atOnce {
		return p, nil
	}
	now := time.Now()
	p.StartsAt, p.ProrationDate = now.UTC().Truncate(time.Second), now.Unix()
	inv, err := c.changeInvoice(ctx, ch, now)
	if err != nil {
		return ChangePreview{}, err
	}
	p.DueNow, p.Credit = inv.AmountDue, max(-inv.Total, 0)
	if inv.Total > 0 {
		p.CreditUsed = inv.Total - inv.AmountDue
	}
	p.CreditsNow = creditsOfLines(inv.Lines, ch.state).Seats
	return p, nil
}

// PreviewFirstPayment returns what a plan costs a workspace that pays for none:
// the first month is due at once, or after the trial when it starts with one. The
// amounts are without VAT, which the payment form adds for the address the owner
// enters there.
func (c *StripeClient) PreviewFirstPayment(ctx context.Context, req ChangeRequest) (ChangePreview, error) {
	price, err := c.Price(ctx, req.PriceID)
	if err != nil {
		return ChangePreview{}, err
	}
	amount, credits := price.Amount*int64(req.Seats), MonthlyAllowance(req.Plan, req.Seats)
	now := time.Now().UTC().Truncate(time.Second)
	p := ChangePreview{
		Plan: req.Plan, Seats: req.Seats, AtOnce: true, StartsAt: now,
		DueNow: amount, Amount: amount, Currency: price.Currency, CreditsNow: credits, MonthlyCredits: credits,
	}
	if req.TrialDays > 0 {
		p.DueNow, p.CreditsNow, p.TrialEndsAt = 0, FreeTrialGrantCredits, new(now.AddDate(0, 0, req.TrialDays))
	}
	return p, nil
}

// changeInvoice returns the invoice of a change that starts at once.
func (c *StripeClient) changeInvoice(ctx context.Context, ch changing, at time.Time) (*stripe.Invoice, error) {
	inv, err := c.sc.V1Invoices.CreatePreview(ctx, &stripe.InvoiceCreatePreviewParams{
		Subscription: stripe.String(ch.state.ID),
		SubscriptionDetails: &stripe.InvoiceCreatePreviewSubscriptionDetailsParams{
			Items: []*stripe.InvoiceCreatePreviewSubscriptionDetailsItemParams{{
				ID:       stripe.String(ch.state.ItemID),
				Price:    stripe.String(ch.priceID),
				Quantity: new(int64(ch.seats)),
			}},
			ProrationBehavior: stripe.String("always_invoice"),
			ProrationDate:     new(at.Unix()),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("preview the change: %w", err)
	}
	return inv, nil
}

// ChangePlan makes the change the owner confirmed. One that starts at once
// applies only when its payment succeeds: after a declined payment the
// subscription is as it was, and the error is a *CardError. With the status
// PaymentConfirm the change waits for the owner to confirm the payment.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) ChangePlan(ctx context.Context, req ChangeRequest) (PaymentOutcome, error) {
	ch, err := c.change(ctx, req)
	if err != nil {
		return PaymentOutcome{}, err
	}
	if ch.changesNothing() {
		return PaymentOutcome{Status: PaymentDone}, nil
	}
	if !ch.atOnce {
		return PaymentOutcome{Status: PaymentDone}, c.scheduleChange(ctx, ch)
	}
	// A date near the end of the period would make the change almost free, and
	// Stripe rejects one from before the period.
	if age := time.Since(req.ProrationDate); age > previewValidFor || age < -time.Minute || req.ProrationDate.Before(ch.state.PeriodStart) {
		return PaymentOutcome{}, ErrPreviewOutdated
	}
	inv, err := c.changeInvoice(ctx, ch, req.ProrationDate)
	if err != nil {
		return PaymentOutcome{}, err
	}
	if inv.AmountDue != req.DueNow {
		return PaymentOutcome{}, ErrPreviewOutdated
	}
	if err := c.releaseSchedule(ctx, ch.sub); err != nil {
		return PaymentOutcome{}, err
	}
	params := &stripe.SubscriptionUpdateParams{
		Items: []*stripe.SubscriptionUpdateItemParams{{
			ID:       stripe.String(ch.state.ItemID),
			Price:    stripe.String(ch.priceID),
			Quantity: new(int64(ch.seats)),
		}},
		PaymentBehavior:   stripe.String("pending_if_incomplete"),
		ProrationBehavior: stripe.String("always_invoice"),
		ProrationDate:     new(req.ProrationDate.Unix()),
	}
	sub, err := c.sc.V1Subscriptions.Update(ctx, ch.state.ID, params)
	// Stripe can have a card that it does not share, so a missing one is a reason
	// only for a request that Stripe rejects, and not for a declined card.
	if serr, ok := errors.AsType[*stripe.Error](err); ok && serr.Type == stripe.ErrorTypeInvalidRequest &&
		inv.AmountDue > 0 && paymentMethodOf(ch.sub) == nil {
		return PaymentOutcome{}, errChangeNoCard
	}
	if err != nil {
		return PaymentOutcome{}, paymentError(err, "change the subscription")
	}
	if sub.PendingUpdate == nil || sub.LatestInvoice == nil {
		return PaymentOutcome{Status: PaymentDone}, nil
	}
	outcome, err := c.invoiceOutcome(ctx, sub.LatestInvoice.ID)
	if _, declined := errors.AsType[*CardError](err); declined {
		// Without its invoice the waiting change ends too.
		if verr := c.voidInvoice(ctx, sub.LatestInvoice.ID); verr != nil {
			return PaymentOutcome{}, errors.Join(verr, err)
		}
	}
	return outcome, err
}

// scheduleChange makes a change start at the end of the paid period.
func (c *StripeClient) scheduleChange(ctx context.Context, ch changing) error {
	if err := c.releaseSchedule(ctx, ch.sub); err != nil {
		return err
	}
	schedule, err := c.sc.V1SubscriptionSchedules.Create(ctx, &stripe.SubscriptionScheduleCreateParams{
		FromSubscription: stripe.String(ch.state.ID),
	})
	if err != nil {
		return fmt.Errorf("create the schedule of the change: %w", err)
	}
	if len(schedule.Phases) == 0 {
		return errors.Join(fmt.Errorf("schedule %s has no phase", schedule.ID), c.release(ctx, schedule.ID))
	}
	now := schedule.Phases[len(schedule.Phases)-1]
	discounts := phaseDiscounts(now)
	params := &stripe.SubscriptionScheduleUpdateParams{
		EndBehavior:       stripe.String(string(stripe.SubscriptionScheduleEndBehaviorRelease)),
		ProrationBehavior: stripe.String("none"),
		Phases: []*stripe.SubscriptionScheduleUpdatePhaseParams{
			{
				StartDate:         new(now.StartDate),
				EndDate:           new(now.EndDate),
				Items:             phaseItem(ch.state.PriceID, ch.state.Seats),
				Discounts:         discounts,
				ProrationBehavior: stripe.String("none"),
			},
			{
				Duration:          &stripe.SubscriptionScheduleUpdatePhaseDurationParams{Interval: stripe.String("month"), IntervalCount: stripe.Int64(1)},
				Items:             phaseItem(ch.priceID, ch.seats),
				Discounts:         discounts,
				ProrationBehavior: stripe.String("none"),
			},
		},
	}
	if _, err := c.sc.V1SubscriptionSchedules.Update(ctx, schedule.ID, params); err != nil {
		return errors.Join(fmt.Errorf("schedule the change: %w", err), c.release(ctx, schedule.ID))
	}
	return nil
}

func phaseItem(priceID string, seats int) []*stripe.SubscriptionScheduleUpdatePhaseItemParams {
	return []*stripe.SubscriptionScheduleUpdatePhaseItemParams{{Price: stripe.String(priceID), Quantity: new(int64(seats))}}
}

func phaseDiscounts(phase *stripe.SubscriptionSchedulePhase) []*stripe.SubscriptionScheduleUpdatePhaseDiscountParams {
	var out []*stripe.SubscriptionScheduleUpdatePhaseDiscountParams
	for _, d := range phase.Discounts {
		switch {
		case d.Discount != nil:
			out = append(out, &stripe.SubscriptionScheduleUpdatePhaseDiscountParams{Discount: stripe.String(d.Discount.ID)})
		case d.PromotionCode != nil:
			out = append(out, &stripe.SubscriptionScheduleUpdatePhaseDiscountParams{PromotionCode: stripe.String(d.PromotionCode.ID)})
		case d.Coupon != nil:
			out = append(out, &stripe.SubscriptionScheduleUpdatePhaseDiscountParams{Coupon: stripe.String(d.Coupon.ID)})
		}
	}
	return out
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
	if err := c.undoChange(ctx, sub); err != nil {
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

// KeepPlan keeps the plan and the seats the workspace has now: it undoes a
// cancellation, a planned change and a change that waits for its payment.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) KeepPlan(ctx context.Context, subscriptionID string) error {
	sub, err := c.subscriptionWithDetails(ctx, subscriptionID)
	if err != nil {
		return err
	}
	if err := c.undoChange(ctx, sub); err != nil {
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

// undoChange ends the change that waits for its payment and the planned one.
func (c *StripeClient) undoChange(ctx context.Context, sub *stripe.Subscription) error {
	if sub.PendingUpdate != nil && sub.LatestInvoice != nil {
		if err := c.voidInvoice(ctx, sub.LatestInvoice.ID); err != nil {
			return err
		}
	}
	return c.releaseSchedule(ctx, sub)
}

// PayOpenInvoice pays the last invoice of the subscription with the card the
// workspace has now: one whose payment failed, or that of a waiting change.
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

func (c *StripeClient) voidInvoice(ctx context.Context, id string) error {
	if _, err := c.sc.V1Invoices.VoidInvoice(ctx, id, nil); err != nil {
		return fmt.Errorf("void the invoice of the change: %w", err)
	}
	return nil
}

// releaseSchedule removes the schedule of a subscription, which stays as it is.
func (c *StripeClient) releaseSchedule(ctx context.Context, sub *stripe.Subscription) error {
	if sub.Schedule == nil {
		return nil
	}
	return c.release(ctx, sub.Schedule.ID)
}

func (c *StripeClient) release(ctx context.Context, scheduleID string) error {
	if _, err := c.sc.V1SubscriptionSchedules.Release(ctx, scheduleID, nil); err != nil {
		return fmt.Errorf("undo the planned change: %w", err)
	}
	return nil
}

// paymentMethodOf returns the payment method for the next invoice of a
// subscription, or nil.
func paymentMethodOf(sub *stripe.Subscription) *stripe.PaymentMethod {
	if sub.DefaultPaymentMethod != nil {
		return sub.DefaultPaymentMethod
	}
	if sub.Customer != nil && sub.Customer.InvoiceSettings != nil {
		return sub.Customer.InvoiceSettings.DefaultPaymentMethod
	}
	return nil
}
