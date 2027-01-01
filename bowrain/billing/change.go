package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// planKey is the metadata of a price, and of the schedule of a change, with its plan.
const planKey = "bowrain_plan"

// PlanPreview is what a plan costs a workspace, and when it starts. An amount is in the
// smallest unit of Currency.
type PlanPreview struct {
	Plan Plan `json:"plan"`
	// AtOnce is true for a plan that starts when the owner confirms and pays. Another one
	// starts at StartsAt, the end of the paid period.
	AtOnce   bool      `json:"at_once"`
	StartsAt time.Time `json:"starts_at"`
	// DueNow is the amount to pay for the plan to start. VATIncluded reports whether it has
	// its VAT, which the payment form adds for a workspace that pays for no plan yet.
	DueNow      int64 `json:"due_now"`
	VATIncluded bool  `json:"vat_included"`
	// Credit is the money for the rest of the period that the workspace has paid for its
	// present plan, with its VAT. DueNow is less by it.
	Credit int64 `json:"credit"`
	// Amount is the price per month, without VAT.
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

// ErrPreviewOutdated is returned for a change that costs more than the owner confirmed.
var ErrPreviewOutdated = errors.New("the change costs more than the confirmed amount")

// Reasons a plan cannot change now.
var (
	errChangeSame        = refusal.New("the workspace has this plan already")
	errChangeOpenInvoice = refusal.New("an invoice is not paid. Pay it before you change the plan")
	errChangeCancelled   = refusal.New("the plan is cancelled. Keep it before you change it")
	errChangeScheduled   = refusal.New("another change is planned. Undo it before you make a new one")
	errChangeWaiting     = refusal.New("another change waits for its payment. Pay or undo it before you make a new one")
	errChangeByContact   = refusal.New("this plan is changed by contacting us")
	errChangeNoCard      = refusal.New("the workspace has no card. Add one before you change the plan")
)

// PreviewFirstPayment returns what a plan costs a workspace that pays for none: the first
// month is due at once, or after trialDays when it starts with a trial.
func (c *StripeClient) PreviewFirstPayment(ctx context.Context, plan Plan, trialDays int) (PlanPreview, error) {
	price, err := c.PlanPrice(ctx, plan)
	if err != nil {
		return PlanPreview{}, err
	}
	credits := CreditsForPlan(plan)
	now := time.Now().UTC().Truncate(time.Second)
	p := PlanPreview{
		Plan: plan, AtOnce: true, StartsAt: now, DueNow: price.Amount, Amount: price.Amount, Currency: price.Currency,
		CreditsNow: credits, MonthlyCredits: credits,
	}
	if trialDays > 0 {
		p.DueNow, p.CreditsNow, p.TrialEndsAt = 0, FreeTrialGrantCredits, new(now.AddDate(0, 0, trialDays))
	}
	return p, nil
}

// startsAtOnce reports whether another plan starts when it is confirmed.
//
// A higher plan does, and a new paid month starts with it. A lower one starts at the end
// of the paid period, because the owner has paid for the present one until then. In a
// trial nothing is paid yet, so every change starts at once.
func (s StripeSubscription) startsAtOnce(plan Plan) bool {
	return s.TrialEnd != nil || plan.rank() > s.Plan.rank()
}

// changing is a subscription with another plan for it.
type changing struct {
	sub    *stripe.Subscription
	state  StripeSubscription
	plan   Plan
	price  Price
	atOnce bool
}

// change reads the subscription and returns the change, or the reason it cannot change
// now.
func (c *StripeClient) change(ctx context.Context, subscriptionID string, plan Plan) (changing, error) {
	sub, err := c.subscriptionWithDetails(ctx, subscriptionID)
	if err != nil {
		return changing{}, err
	}
	ch := changing{sub: sub, state: stripeSubscription(sub), plan: plan}
	ch.atOnce = ch.state.startsAtOnce(plan)
	status := ch.state.Status
	switch {
	case !ch.state.Plan.Spec().SelfServe():
		return ch, errChangeByContact
	case sub.PendingUpdate != nil:
		return ch, errChangeWaiting
	case status != stripe.SubscriptionStatusActive && status != stripe.SubscriptionStatusTrialing:
		return ch, errChangeOpenInvoice
	case ch.state.CancelAt != nil:
		return ch, errChangeCancelled
	case nextPhase(sub.Schedule) != nil:
		return ch, errChangeScheduled
	case plan == ch.state.Plan:
		return ch, errChangeSame
	}
	ch.price, err = c.PlanPrice(ctx, plan)
	return ch, err
}

// PreviewChange returns what another plan costs a workspace with a paid plan. Nothing
// changes in Stripe.
func (c *StripeClient) PreviewChange(ctx context.Context, subscriptionID string, plan Plan) (PlanPreview, error) {
	ch, err := c.change(ctx, subscriptionID, plan)
	if err != nil {
		return PlanPreview{}, err
	}
	p := PlanPreview{
		Plan: plan, AtOnce: ch.atOnce, StartsAt: ch.state.PeriodEnd, VATIncluded: true,
		Amount: ch.price.Amount, Currency: ch.price.Currency,
		MonthlyCredits: CreditsForPlan(plan), TrialEndsAt: ch.state.TrialEnd,
	}
	if !ch.atOnce {
		return p, nil
	}
	p.StartsAt = time.Now().UTC().Truncate(time.Second)
	if ch.state.TrialEnd != nil {
		return p, nil
	}
	inv, err := c.changeInvoice(ctx, ch)
	if err != nil {
		return PlanPreview{}, err
	}
	p.DueNow, p.Credit, p.CreditsNow = inv.AmountDue, creditOn(inv), p.MonthlyCredits
	return p, nil
}

// changeInvoice returns the invoice of a higher plan that starts now: a whole month of
// the plan, less the money for the rest of the present period.
func (c *StripeClient) changeInvoice(ctx context.Context, ch changing) (*stripe.Invoice, error) {
	inv, err := c.sc.V1Invoices.CreatePreview(ctx, &stripe.InvoiceCreatePreviewParams{
		Subscription: stripe.String(ch.state.ID),
		SubscriptionDetails: &stripe.InvoiceCreatePreviewSubscriptionDetailsParams{
			Items: []*stripe.InvoiceCreatePreviewSubscriptionDetailsItemParams{{
				ID:       stripe.String(ch.state.ItemID),
				Price:    stripe.String(ch.price.ID),
				Quantity: new(int64(1)),
			}},
			BillingCycleAnchor: &stripe.InvoiceCreatePreviewSubscriptionDetailsBillingCycleAnchorParams{Type: stripe.String("now")},
			ProrationBehavior:  stripe.String("always_invoice"),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("preview the change: %w", err)
	}
	return inv, nil
}

// creditOn returns the money that an invoice takes over from an earlier payment, with its
// VAT. It is for the rest of a period whose plan was replaced.
func creditOn(inv *stripe.Invoice) int64 {
	if inv.Lines == nil {
		return 0
	}
	var credit int64
	for _, line := range inv.Lines.Data {
		if line.Amount >= 0 {
			continue
		}
		credit -= line.Amount
		for _, tax := range line.Taxes {
			if tax.TaxBehavior == stripe.InvoiceLineItemTaxTaxBehaviorExclusive {
				credit -= tax.Amount
			}
		}
	}
	return credit
}

// ChangePlan makes the change that the owner confirmed, for at most dueNow. One that
// starts at once applies only when its payment succeeds: after a declined payment the
// subscription is as it was, and the error is a *CardError. With the status
// PaymentConfirm the change waits for the owner to confirm the payment.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) ChangePlan(ctx context.Context, subscriptionID string, plan Plan, dueNow int64) (PaymentOutcome, error) {
	ch, err := c.change(ctx, subscriptionID, plan)
	// A second request for the same change.
	if errors.Is(err, errChangeSame) || errors.Is(err, errChangeScheduled) && ch.state.PlannedPlan == plan {
		return PaymentOutcome{Status: PaymentDone}, nil
	}
	if err != nil {
		return PaymentOutcome{}, err
	}
	if !ch.atOnce {
		return PaymentOutcome{Status: PaymentDone}, c.scheduleChange(ctx, ch)
	}
	params := &stripe.SubscriptionUpdateParams{
		Items: []*stripe.SubscriptionUpdateItemParams{{
			ID:       stripe.String(ch.state.ItemID),
			Price:    stripe.String(ch.price.ID),
			Quantity: new(int64(1)),
		}},
		ProrationBehavior: stripe.String("none"),
	}
	if ch.state.TrialEnd == nil {
		// Stripe takes no time for which the amount was calculated, so a change costs more
		// with each hour. This is the last look at the amount before the payment.
		inv, err := c.changeInvoice(ctx, ch)
		if err != nil {
			return PaymentOutcome{}, err
		}
		if inv.AmountDue > dueNow {
			return PaymentOutcome{}, ErrPreviewOutdated
		}
		params.ProrationBehavior = stripe.String("always_invoice")
		params.PaymentBehavior = stripe.String("pending_if_incomplete")
		params.BillingCycleAnchorNow = new(true)
	}
	if err := c.releaseSchedule(ctx, ch.state); err != nil {
		return PaymentOutcome{}, err
	}
	sub, err := c.sc.V1Subscriptions.Update(ctx, ch.state.ID, params)
	// Stripe can have a card that it does not share, so a missing one is a reason only for
	// a request that Stripe rejects, and not for a declined card.
	if serr, ok := errors.AsType[*stripe.Error](err); ok && serr.Type == stripe.ErrorTypeInvalidRequest && chargedCard(ch.sub) == nil {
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
	if err := c.releaseSchedule(ctx, ch.state); err != nil {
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
		Metadata:          map[string]string{planKey: string(ch.plan)},
		Phases: []*stripe.SubscriptionScheduleUpdatePhaseParams{
			{
				StartDate:         new(now.StartDate),
				EndDate:           new(now.EndDate),
				Items:             phaseItem(ch.state.PriceID),
				Discounts:         discounts,
				ProrationBehavior: stripe.String("none"),
			},
			{
				Duration:          &stripe.SubscriptionScheduleUpdatePhaseDurationParams{Interval: stripe.String("month"), IntervalCount: new(int64(1))},
				Items:             phaseItem(ch.price.ID),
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

func phaseItem(priceID string) []*stripe.SubscriptionScheduleUpdatePhaseItemParams {
	return []*stripe.SubscriptionScheduleUpdatePhaseItemParams{{Price: stripe.String(priceID), Quantity: new(int64(1))}}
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
	// Stripe rejects a cancellation while a schedule has the subscription.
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

// KeepPlan keeps the present plan: it undoes a cancellation, a planned change, and a
// change that waits for its payment.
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

// undoChange ends the change that waits for its payment, and the planned one.
func (c *StripeClient) undoChange(ctx context.Context, sub *stripe.Subscription) error {
	if sub.PendingUpdate != nil && sub.LatestInvoice != nil {
		if err := c.voidInvoice(ctx, sub.LatestInvoice.ID); err != nil {
			return err
		}
	}
	return c.releaseSchedule(ctx, stripeSubscription(sub))
}

func (c *StripeClient) voidInvoice(ctx context.Context, id string) error {
	if _, err := c.sc.V1Invoices.VoidInvoice(ctx, id, nil); err != nil {
		return fmt.Errorf("void the invoice of the change: %w", err)
	}
	return nil
}

// PayOpenInvoice pays the last invoice with the card that the workspace has now: one
// whose payment failed, or the one of a waiting change.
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

// releaseSchedule removes the schedule of a subscription, which stays as it is.
func (c *StripeClient) releaseSchedule(ctx context.Context, sub StripeSubscription) error {
	if sub.ScheduleID == "" {
		return nil
	}
	return c.release(ctx, sub.ScheduleID)
}

func (c *StripeClient) release(ctx context.Context, scheduleID string) error {
	if _, err := c.sc.V1SubscriptionSchedules.Release(ctx, scheduleID, nil); err != nil {
		return fmt.Errorf("release the schedule %s: %w", scheduleID, err)
	}
	return nil
}
